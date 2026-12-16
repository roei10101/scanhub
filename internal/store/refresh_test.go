package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/roei10101/scanhub/internal/store"
	"github.com/roei10101/scanhub/internal/testdb"
)

func newUserWithToken(t *testing.T, s *store.Store, hash string) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	u, err := s.CreateUser(ctx, uuid.NewString()+"@example.com", "hash")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateRefreshToken(ctx, u.ID, uuid.New(), []byte(hash), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	return u.ID
}

func TestRotateRefreshTokenChainsWithinFamily(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	userID := newUserWithToken(t, s, "a")
	exp := time.Now().Add(time.Hour)

	got, err := s.RotateRefreshToken(ctx, []byte("a"), []byte("b"), exp)
	if err != nil || got != userID {
		t.Fatalf("rotate a: %s, %v; want %s", got, err, userID)
	}
	if got, err := s.RotateRefreshToken(ctx, []byte("b"), []byte("c"), exp); err != nil || got != userID {
		t.Fatalf("rotate b: %s, %v", got, err)
	}
}

func TestRotateRefreshTokenReuseRevokesFamily(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	newUserWithToken(t, s, "a")
	exp := time.Now().Add(time.Hour)

	if _, err := s.RotateRefreshToken(ctx, []byte("a"), []byte("b"), exp); err != nil {
		t.Fatal(err)
	}
	// "a" was already rotated: presenting it again is reuse.
	if _, err := s.RotateRefreshToken(ctx, []byte("a"), []byte("x"), exp); !errors.Is(err, store.ErrRefreshReused) {
		t.Fatalf("reuse: got %v, want ErrRefreshReused", err)
	}
	// The legitimate successor "b" is revoked along with it.
	if _, err := s.RotateRefreshToken(ctx, []byte("b"), []byte("c"), exp); !errors.Is(err, store.ErrRefreshReused) {
		t.Fatalf("successor after reuse: got %v, want ErrRefreshReused", err)
	}
}

func TestRotateRefreshTokenRejectsUnknownAndExpired(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	exp := time.Now().Add(time.Hour)

	if _, err := s.RotateRefreshToken(ctx, []byte("nope"), []byte("b"), exp); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown: got %v, want ErrNotFound", err)
	}

	u, err := s.CreateUser(ctx, "old@example.com", "hash")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateRefreshToken(ctx, u.ID, uuid.New(), []byte("old"), time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RotateRefreshToken(ctx, []byte("old"), []byte("b"), exp); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("expired: got %v, want ErrNotFound", err)
	}
	n, err := s.DeleteExpiredRefreshTokens(ctx, time.Now())
	if err != nil || n != 1 {
		t.Errorf("DeleteExpiredRefreshTokens = %d, %v; want 1", n, err)
	}
}

func TestRevokeRefreshFamily(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	newUserWithToken(t, s, "a")
	other := newUserWithToken(t, s, "other")
	exp := time.Now().Add(time.Hour)

	if _, err := s.RotateRefreshToken(ctx, []byte("a"), []byte("b"), exp); err != nil {
		t.Fatal(err)
	}
	// Revoking by an old token in the chain also revokes the current one.
	if err := s.RevokeRefreshFamily(ctx, []byte("a")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RotateRefreshToken(ctx, []byte("b"), []byte("c"), exp); !errors.Is(err, store.ErrRefreshReused) {
		t.Errorf("after logout: got %v, want ErrRefreshReused", err)
	}
	if err := s.RevokeRefreshFamily(ctx, []byte("unknown")); err != nil {
		t.Errorf("unknown token: %v", err)
	}
	if got, err := s.RotateRefreshToken(ctx, []byte("other"), []byte("o2"), exp); err != nil || got != other {
		t.Errorf("another user's family was touched: %s, %v", got, err)
	}
}
