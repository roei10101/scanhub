package store_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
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

func TestDeleteUserRemovesEverythingTheyOwn(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	userID := newUserWithToken(t, s, "mine")
	other := newUserWithToken(t, s, "theirs")
	scan := store.NewScan{Kind: store.KindToolsentry, Input: []byte(`{}`)}

	var ids []uuid.UUID
	for range 3 {
		sc, err := s.CreateScan(ctx, userID, scan)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, sc.ID)
	}
	queued, running, finished := ids[0], ids[1], ids[2]
	if _, err := s.ClaimScan(ctx, running); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CancelScan(ctx, userID, finished); err != nil {
		t.Fatal(err)
	}
	theirs, err := s.CreateScan(ctx, other, scan)
	if err != nil {
		t.Fatal(err)
	}

	active, err := s.DeleteUser(ctx, userID, "hash")
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 2 || !slices.Contains(active, queued) || !slices.Contains(active, running) {
		t.Errorf("active scans %v, want %s and %s", active, queued, running)
	}

	if _, err := s.UserByID(ctx, userID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("user: got %v, want ErrNotFound", err)
	}
	for _, id := range ids {
		if _, err := s.GetScan(ctx, userID, id); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("scan %s: got %v, want ErrNotFound", id, err)
		}
	}
	exp := time.Now().Add(time.Hour)
	if _, err := s.RotateRefreshToken(ctx, []byte("mine"), []byte("mine2"), exp); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("refresh token: got %v, want ErrNotFound", err)
	}
	// A worker still running the scan must find it gone, not fail.
	if err := s.CompleteScan(ctx, running, []byte(`{}`)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("complete: got %v, want ErrNotFound", err)
	}

	if _, err := s.GetScan(ctx, other, theirs.ID); err != nil {
		t.Errorf("another user's scan: %v", err)
	}
	if _, err := s.RotateRefreshToken(ctx, []byte("theirs"), []byte("theirs2"), exp); err != nil {
		t.Errorf("another user's login: %v", err)
	}
}

func TestDeleteUserNeedsTheCurrentHash(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	userID := newUserWithToken(t, s, "a")

	if _, err := s.DeleteUser(ctx, userID, "stale"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("got %v, want ErrNotFound", err)
	}
	if _, err := s.UserByID(ctx, userID); err != nil {
		t.Errorf("user is gone after a refused delete: %v", err)
	}
}
