package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/roei10101/scanhub/internal/store"
	"github.com/roei10101/scanhub/internal/testdb"
)

const callbackHook = "https://hooks.example.com/scanhub"

// runningScan returns a scan that a worker has claimed.
func runningScan(t *testing.T, s *store.Store, userID uuid.UUID, callbackURL string) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	scan, err := s.CreateScan(ctx, userID, store.NewScan{
		Kind: store.KindToolsentry, Input: json.RawMessage(`[]`), CallbackURL: callbackURL,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimScan(ctx, scan.ID); err != nil {
		t.Fatal(err)
	}
	return scan.ID
}

func claimCallbacks(t *testing.T, s *store.Store, lease time.Duration, limit int) []store.Callback {
	t.Helper()
	got, err := s.ClaimCallbacks(context.Background(), lease, limit)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestCallbackIsDueOnceTheScanFinishes(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	u := newUser(t, s, "due@example.com")

	id := runningScan(t, s, u.ID, callbackHook)
	plain := runningScan(t, s, u.ID, "")
	canceled := runningScan(t, s, u.ID, callbackHook)
	if got := claimCallbacks(t, s, time.Minute, 10); len(got) != 0 {
		t.Fatalf("claimed %+v before any scan finished", got)
	}

	if err := s.FailScan(ctx, id, "bad input"); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteScan(ctx, plain, json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CancelScan(ctx, u.ID, canceled); err != nil {
		t.Fatal(err)
	}

	got := claimCallbacks(t, s, time.Minute, 10)
	if len(got) != 1 {
		t.Fatalf("claimed %+v, want only the failed scan with a callback", got)
	}
	c := got[0]
	if c.ScanID != id || c.URL != callbackHook || c.Kind != store.KindToolsentry ||
		c.Status != store.StatusFailed || c.Error != "bad input" || c.Attempts != 1 || c.FinishedAt.IsZero() {
		t.Errorf("callback = %+v", c)
	}
}

func TestClaimedCallbackReturnsUnlessFinished(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	u := newUser(t, s, "lease@example.com")
	id := runningScan(t, s, u.ID, callbackHook)
	if err := s.CompleteScan(ctx, id, json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}

	const lease = 200 * time.Millisecond
	first := claimCallbacks(t, s, lease, 10)
	if len(first) != 1 {
		t.Fatalf("claimed %d callbacks, want 1", len(first))
	}
	if again := claimCallbacks(t, s, lease, 10); len(again) != 0 {
		t.Fatalf("claimed %+v while another claim was running", again)
	}

	time.Sleep(lease + 50*time.Millisecond)
	second := claimCallbacks(t, s, lease, 10)
	if len(second) != 1 || second[0] != first[0] {
		t.Fatalf("after the lease: claimed %+v, want %+v again", second, first)
	}

	if err := s.FinishCallback(ctx, id); err != nil {
		t.Fatal(err)
	}
	time.Sleep(lease + 50*time.Millisecond)
	if got := claimCallbacks(t, s, lease, 10); len(got) != 0 {
		t.Errorf("claimed %+v after the callback was finished", got)
	}
}

func TestClaimCallbacksTakesTheOldestFirst(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	u := newUser(t, s, "order@example.com")
	var ids []uuid.UUID
	for range 3 {
		id := runningScan(t, s, u.ID, callbackHook)
		if err := s.CompleteScan(ctx, id, json.RawMessage(`{}`)); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}

	claimed := map[uuid.UUID]bool{}
	for _, c := range claimCallbacks(t, s, time.Minute, 2) {
		claimed[c.ScanID] = true
	}
	if len(claimed) != 2 || !claimed[ids[0]] || !claimed[ids[1]] {
		t.Errorf("claimed %v, want the first two of %v", claimed, ids)
	}
	if rest := claimCallbacks(t, s, time.Minute, 2); len(rest) != 1 || rest[0].ScanID != ids[2] {
		t.Errorf("then claimed %+v, want %v", rest, ids[2])
	}
}

func TestFinishCallbackOfADeletedScan(t *testing.T) {
	s := store.New(testdb.New(t))
	if err := s.FinishCallback(context.Background(), uuid.New()); err != nil {
		t.Errorf("FinishCallback = %v, want nil", err)
	}
}

func TestPostponedCallbackComesBackLater(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	u := newUser(t, s, "postpone@example.com")
	id := runningScan(t, s, u.ID, callbackHook)
	if err := s.CompleteScan(ctx, id, json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	first := claimCallbacks(t, s, time.Minute, 10)
	if len(first) != 1 {
		t.Fatalf("claimed %d callbacks, want 1", len(first))
	}

	// Shorter than the lease, so it is the postponement that counts.
	const delay = 300 * time.Millisecond
	if err := s.PostponeCallback(ctx, id, delay); err != nil {
		t.Fatal(err)
	}
	if got := claimCallbacks(t, s, time.Minute, 10); len(got) != 0 {
		t.Fatalf("claimed %+v before the delay was over", got)
	}
	time.Sleep(delay + 50*time.Millisecond)
	if again := claimCallbacks(t, s, time.Minute, 10); len(again) != 1 || again[0] != first[0] {
		t.Errorf("claimed %+v, want %+v again", again, first)
	}
}

func TestRedeliverCallback(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	u := newUser(t, s, "redeliver@example.com")
	other := newUser(t, s, "other@example.com")

	id := runningScan(t, s, u.ID, callbackHook)
	if err := s.RedeliverCallback(ctx, u.ID, id); !errors.Is(err, store.ErrConflict) {
		t.Errorf("running scan: %v, want ErrConflict", err)
	}
	if err := s.CompleteScan(ctx, id, json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	first := claimCallbacks(t, s, time.Minute, 10)
	if len(first) != 1 {
		t.Fatalf("claimed %d callbacks, want 1", len(first))
	}

	if err := s.PostponeCallback(ctx, id, time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := s.RedeliverCallback(ctx, other.ID, id); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another user's scan: %v, want ErrNotFound", err)
	}
	if got := claimCallbacks(t, s, time.Minute, 10); len(got) != 0 {
		t.Fatalf("claimed %+v, want the postponed callback to keep waiting", got)
	}

	for _, state := range []string{"postponed", "finished"} {
		if state == "finished" {
			if err := s.FinishCallback(ctx, id); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.RedeliverCallback(ctx, u.ID, id); err != nil {
			t.Fatalf("%s callback: %v", state, err)
		}
		if got := claimCallbacks(t, s, time.Minute, 10); len(got) != 1 || got[0] != first[0] {
			t.Errorf("%s callback: claimed %+v, want %+v again", state, got, first)
		}
	}
}

func TestRedeliverCallbackWithNothingToSend(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	u := newUser(t, s, "nothing@example.com")

	plain := runningScan(t, s, u.ID, "")
	if err := s.CompleteScan(ctx, plain, json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	canceled := runningScan(t, s, u.ID, callbackHook)
	if _, err := s.CancelScan(ctx, u.ID, canceled); err != nil {
		t.Fatal(err)
	}

	cases := map[string]struct {
		id   uuid.UUID
		want error
	}{
		"no callback URL": {plain, store.ErrNoCallback},
		"canceled":        {canceled, store.ErrConflict},
		"unknown scan":    {uuid.New(), store.ErrNotFound},
	}
	for name, tc := range cases {
		if err := s.RedeliverCallback(ctx, u.ID, tc.id); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
	if got := claimCallbacks(t, s, time.Minute, 10); len(got) != 0 {
		t.Errorf("claimed %+v, want none", got)
	}
}
