package store_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/roei10101/scanhub/internal/store"
	"github.com/roei10101/scanhub/internal/testdb"
)

func newKeyOwner(t *testing.T, s *store.Store) uuid.UUID {
	t.Helper()
	u, err := s.CreateUser(context.Background(), uuid.NewString()+"@example.com", "hash")
	if err != nil {
		t.Fatal(err)
	}
	return u.ID
}

func TestAPIKeyLifecycle(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	owner, other := newKeyOwner(t, s), newKeyOwner(t, s)

	key, err := s.CreateAPIKey(ctx, owner, "hash", store.NewAPIKey{Name: "ci", Hint: "shk_abcd", Hash: []byte("k1")})
	if err != nil {
		t.Fatal(err)
	}
	if key.Name != "ci" || key.Hint != "shk_abcd" || key.ExpiresAt != nil || key.LastUsedAt != nil {
		t.Errorf("created key = %+v", key)
	}

	if got, useErr := s.UseAPIKey(ctx, []byte("k1")); useErr != nil || got != owner {
		t.Fatalf("UseAPIKey = %s, %v; want %s", got, useErr, owner)
	}
	keys, err := s.ListAPIKeys(ctx, owner)
	if err != nil || len(keys) != 1 || keys[0].LastUsedAt == nil {
		t.Fatalf("ListAPIKeys = %+v, %v; want one used key", keys, err)
	}
	// A second use within the minute does not write again.
	if _, err := s.UseAPIKey(ctx, []byte("k1")); err != nil {
		t.Fatal(err)
	}
	again, err := s.ListAPIKeys(ctx, owner)
	if err != nil || !again[0].LastUsedAt.Equal(*keys[0].LastUsedAt) {
		t.Errorf("last use moved from %v to %v, %v", keys[0].LastUsedAt, again[0].LastUsedAt, err)
	}

	if keys, err := s.ListAPIKeys(ctx, other); err != nil || len(keys) != 0 {
		t.Errorf("another user sees %+v, %v", keys, err)
	}
	if err := s.DeleteAPIKey(ctx, other, key.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("delete by another user: got %v, want ErrNotFound", err)
	}
	if err := s.DeleteAPIKey(ctx, owner, key.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UseAPIKey(ctx, []byte("k1")); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("use after delete: got %v, want ErrNotFound", err)
	}
}

func TestUseAPIKeyRejectsExpired(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	owner := newKeyOwner(t, s)

	for hash, tc := range map[string]struct {
		in   time.Duration
		want error
	}{
		"past":   {-time.Minute, store.ErrNotFound},
		"future": {time.Hour, nil},
	} {
		exp := time.Now().Add(tc.in)
		if _, err := s.CreateAPIKey(ctx, owner, "hash", store.NewAPIKey{Name: hash, Hash: []byte(hash), ExpiresAt: &exp}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.UseAPIKey(ctx, []byte(hash)); !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v, want %v", hash, err, tc.want)
		}
	}
}

func TestCreateAPIKeyChecksPasswordHash(t *testing.T) {
	s := store.New(testdb.New(t))
	owner := newKeyOwner(t, s)
	_, err := s.CreateAPIKey(context.Background(), owner, "outdated", store.NewAPIKey{Name: "ci", Hash: []byte("k")})
	if !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v, want ErrNotFound", err)
	}
}

func TestCreateAPIKeyLimitHoldsUnderConcurrency(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	owner := newKeyOwner(t, s)

	errs := make([]error, store.MaxAPIKeys+5)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() {
			_, errs[i] = s.CreateAPIKey(ctx, owner, "hash", store.NewAPIKey{Name: "ci", Hash: fmt.Appendf(nil, "k%d", i)})
		})
	}
	wg.Wait()

	var refused int
	for _, err := range errs {
		switch {
		case errors.Is(err, store.ErrTooManyAPIKeys):
			refused++
		case err != nil:
			t.Errorf("unexpected error: %v", err)
		}
	}
	if refused != 5 {
		t.Errorf("%d creations refused, want 5", refused)
	}
}

func TestDeleteUserRemovesAPIKeys(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	owner := newKeyOwner(t, s)
	if _, err := s.CreateAPIKey(ctx, owner, "hash", store.NewAPIKey{Name: "ci", Hash: []byte("k")}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteUser(ctx, owner, "hash"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UseAPIKey(ctx, []byte("k")); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v, want ErrNotFound", err)
	}
}
