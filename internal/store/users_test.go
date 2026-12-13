package store_test

import (
	"context"
	"errors"
	"testing"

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
