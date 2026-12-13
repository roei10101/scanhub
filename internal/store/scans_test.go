package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/roei10101/scanhub/internal/store"
	"github.com/roei10101/scanhub/internal/testdb"
)

func newUser(t *testing.T, s *store.Store, email string) store.User {
	t.Helper()
	u, err := s.CreateUser(context.Background(), email, "hash")
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestCreateAndGetScan(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	owner := newUser(t, s, "owner@example.com")
	other := newUser(t, s, "other@example.com")

	input := json.RawMessage(`{"tools": []}`)
	created, err := s.CreateScan(ctx, owner.ID, store.KindToolsentry, input)
	if err != nil {
		t.Fatal(err)
	}
	if created.Status != store.StatusQueued || created.Attempts != 0 {
		t.Errorf("new scan: %+v", created)
	}

	got, err := s.GetScan(ctx, owner.ID, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != store.KindToolsentry || string(got.Input) != `{"tools": []}` {
		t.Errorf("got %+v", got)
	}

	if _, err := s.GetScan(ctx, other.ID, created.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another user's scan: got %v, want ErrNotFound", err)
	}
}
