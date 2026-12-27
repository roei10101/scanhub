package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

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
	created, err := s.CreateScan(ctx, owner.ID, store.NewScan{Kind: store.KindToolsentry, Input: input})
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

func TestScanCallbackURL(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	u := newUser(t, s, "hooks@example.com")
	const hook = "https://hooks.example.com/scanhub"

	plain, err := s.CreateScan(ctx, u.ID, store.NewScan{Kind: store.KindToolsentry, Input: json.RawMessage(`[]`)})
	if err != nil {
		t.Fatal(err)
	}
	if plain.CallbackURL != "" {
		t.Errorf("scan without callback: CallbackURL = %q", plain.CallbackURL)
	}

	withHook, err := s.CreateScan(ctx, u.ID, store.NewScan{Kind: store.KindToolsentry, Input: json.RawMessage(`[]`), CallbackURL: hook})
	if err != nil {
		t.Fatal(err)
	}
	// The worker reads the URL from the claimed row.
	claimed, err := s.ClaimScan(ctx, withHook.ID)
	if err != nil {
		t.Fatal(err)
	}
	if claimed.CallbackURL != hook {
		t.Errorf("claimed CallbackURL = %q, want %q", claimed.CallbackURL, hook)
	}

	idem, _, err := s.CreateScanIdempotent(ctx, u.ID, store.NewScan{Kind: store.KindToolsentry, Input: json.RawMessage(`[]`), CallbackURL: hook}, "k", []byte("h"))
	if err != nil {
		t.Fatal(err)
	}
	replay, created, err := s.CreateScanIdempotent(ctx, u.ID, store.NewScan{Kind: store.KindToolsentry, Input: json.RawMessage(`[]`), CallbackURL: hook}, "k", []byte("h"))
	if err != nil || created {
		t.Fatalf("replay: created=%v err=%v", created, err)
	}
	if idem.CallbackURL != hook || replay.CallbackURL != hook {
		t.Errorf("idempotent CallbackURL = %q / %q", idem.CallbackURL, replay.CallbackURL)
	}
}

func TestListScansPaginates(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	u := newUser(t, s, "dana@example.com")
	other := newUser(t, s, "other@example.com")

	var ids []string
	for range 5 {
		sc, err := s.CreateScan(ctx, u.ID, store.NewScan{Kind: store.KindToolsentry, Input: json.RawMessage(`[]`)})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, sc.ID.String())
	}
	if _, err := s.CreateScan(ctx, other.ID, store.NewScan{Kind: store.KindToolsentry, Input: json.RawMessage(`[]`)}); err != nil {
		t.Fatal(err)
	}

	var seen []string
	cursor := ""
	for pages := 0; ; pages++ {
		if pages > 5 {
			t.Fatal("pagination does not terminate")
		}
		page, err := s.ListScans(ctx, u.ID, store.ScanFilter{}, cursor, 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, sc := range page.Scans {
			seen = append(seen, sc.ID.String())
		}
		if page.Next == "" {
			break
		}
		cursor = page.Next
	}

	if len(seen) != len(ids) {
		t.Fatalf("saw %d scans, want %d", len(seen), len(ids))
	}
	for i := range ids { // newest first
		if seen[i] != ids[len(ids)-1-i] {
			t.Errorf("position %d: got %s, want %s", i, seen[i], ids[len(ids)-1-i])
		}
	}
}

func TestListScansFilters(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	u := newUser(t, s, "dana@example.com")

	create := func(kind store.Kind) store.Scan {
		t.Helper()
		sc, err := s.CreateScan(ctx, u.ID, store.NewScan{Kind: kind, Input: json.RawMessage(`{}`)})
		if err != nil {
			t.Fatal(err)
		}
		return sc
	}
	queuedTS := create(store.KindToolsentry)
	failedTS := create(store.KindToolsentry)
	if _, err := s.ClaimScan(ctx, failedTS.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.FailScan(ctx, failedTS.ID, "boom"); err != nil {
		t.Fatal(err)
	}
	queuedIE := create(store.KindInjecteval)
	canceledIE := create(store.KindInjecteval)
	if _, err := s.CancelScan(ctx, u.ID, canceledIE.ID); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name   string
		filter store.ScanFilter
		want   []store.Scan // newest first
	}{
		{"none", store.ScanFilter{}, []store.Scan{canceledIE, queuedIE, failedTS, queuedTS}},
		{"kind", store.ScanFilter{Kinds: []store.Kind{store.KindToolsentry}}, []store.Scan{failedTS, queuedTS}},
		{"status", store.ScanFilter{Statuses: []store.Status{store.StatusQueued}}, []store.Scan{queuedIE, queuedTS}},
		{"any of several statuses", store.ScanFilter{
			Statuses: []store.Status{store.StatusFailed, store.StatusCanceled},
		}, []store.Scan{canceledIE, failedTS}},
		{"kind and status", store.ScanFilter{
			Kinds:    []store.Kind{store.KindInjecteval},
			Statuses: []store.Status{store.StatusQueued},
		}, []store.Scan{queuedIE}},
		{"no match", store.ScanFilter{Statuses: []store.Status{store.StatusSucceeded}}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			page, err := s.ListScans(ctx, u.ID, tt.filter, "", 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(page.Scans) != len(tt.want) {
				t.Fatalf("got %d scans, want %d", len(page.Scans), len(tt.want))
			}
			for i, sc := range page.Scans {
				if sc.ID != tt.want[i].ID {
					t.Errorf("position %d: got %s, want %s", i, sc.ID, tt.want[i].ID)
				}
			}
		})
	}

	// The cursor still works under a filter: page through one at a time.
	f := store.ScanFilter{Kinds: []store.Kind{store.KindInjecteval}}
	first, err := s.ListScans(ctx, u.ID, f, "", 1)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.ListScans(ctx, u.ID, f, first.Next, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Scans) != 1 || second.Scans[0].ID != queuedIE.ID || second.Next != "" {
		t.Errorf("second filtered page: %+v", second)
	}
}

func TestListScansSummary(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	u := newUser(t, s, "dana@example.com")
	sc, err := s.CreateScan(ctx, u.ID, store.NewScan{
		Kind: store.KindToolsentry, Input: json.RawMessage(`{"document": []}`), CallbackURL: "https://example.com/hook",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimScan(ctx, sc.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteScan(ctx, sc.ID, json.RawMessage(`{"findings": []}`)); err != nil {
		t.Fatal(err)
	}

	full, err := s.ListScans(ctx, u.ID, store.ScanFilter{}, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	summary, err := s.ListScans(ctx, u.ID, store.ScanFilter{Summary: true}, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(full.Scans) != 1 || len(summary.Scans) != 1 {
		t.Fatalf("got %d and %d scans, want 1 each", len(full.Scans), len(summary.Scans))
	}
	want := full.Scans[0]
	if want.Input == nil || want.Result == nil {
		t.Fatalf("full listing lost its documents: %+v", want)
	}
	want.Input, want.Result = nil, nil
	if !reflect.DeepEqual(summary.Scans[0], want) {
		t.Errorf("summary differs in more than the documents:\n got %+v\nwant %+v", summary.Scans[0], want)
	}
}

func TestScanLifecycle(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	u := newUser(t, s, "dana@example.com")

	sc, err := s.CreateScan(ctx, u.ID, store.NewScan{Kind: store.KindToolsentry, Input: json.RawMessage(`[]`)})
	if err != nil {
		t.Fatal(err)
	}

	claimed, err := s.ClaimScan(ctx, sc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if claimed.Status != store.StatusRunning || claimed.Attempts != 1 || claimed.StartedAt == nil {
		t.Errorf("claimed: %+v", claimed)
	}
	if _, err := s.ClaimScan(ctx, sc.ID); !errors.Is(err, store.ErrConflict) {
		t.Errorf("second claim: got %v, want ErrConflict", err)
	}

	if err := s.RequeueScan(ctx, sc.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimScan(ctx, sc.ID); err != nil {
		t.Fatalf("claim after requeue: %v", err)
	}

	if err := s.CompleteScan(ctx, sc.ID, json.RawMessage(`{"findings": []}`)); err != nil {
		t.Fatal(err)
	}
	done, err := s.GetScan(ctx, u.ID, sc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if done.Status != store.StatusSucceeded || done.Attempts != 2 || done.FinishedAt == nil {
		t.Errorf("finished: %+v", done)
	}
	if err := s.FailScan(ctx, sc.ID, "late failure"); !errors.Is(err, store.ErrConflict) {
		t.Errorf("fail after success: got %v, want ErrConflict", err)
	}
}

func TestCancelScan(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	u := newUser(t, s, "dana@example.com")
	other := newUser(t, s, "other@example.com")

	sc, err := s.CreateScan(ctx, u.ID, store.NewScan{Kind: store.KindToolsentry, Input: json.RawMessage(`[]`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CancelScan(ctx, other.ID, sc.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("cancel by another user: got %v, want ErrNotFound", err)
	}
	canceled, err := s.CancelScan(ctx, u.ID, sc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if canceled.Status != store.StatusCanceled {
		t.Errorf("status %s, want canceled", canceled.Status)
	}
	if _, err := s.CancelScan(ctx, u.ID, sc.ID); !errors.Is(err, store.ErrConflict) {
		t.Errorf("cancel twice: got %v, want ErrConflict", err)
	}
	if _, err := s.ClaimScan(ctx, sc.ID); !errors.Is(err, store.ErrConflict) {
		t.Errorf("claim canceled scan: got %v, want ErrConflict", err)
	}
}

func TestCancelRunningScan(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	u := newUser(t, s, "dana@example.com")

	sc, err := s.CreateScan(ctx, u.ID, store.NewScan{Kind: store.KindToolsentry, Input: json.RawMessage(`[]`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimScan(ctx, sc.ID); err != nil {
		t.Fatal(err)
	}
	canceled, err := s.CancelScan(ctx, u.ID, sc.ID)
	if err != nil {
		t.Fatalf("cancel running scan: %v", err)
	}
	if canceled.Status != store.StatusCanceled || canceled.FinishedAt == nil {
		t.Errorf("canceled: %+v", canceled)
	}
	// The worker that was running it must not overwrite the cancel.
	if err := s.CompleteScan(ctx, sc.ID, json.RawMessage(`{}`)); !errors.Is(err, store.ErrConflict) {
		t.Errorf("complete after cancel: got %v, want ErrConflict", err)
	}
	if err := s.RequeueScan(ctx, sc.ID); !errors.Is(err, store.ErrConflict) {
		t.Errorf("requeue after cancel: got %v, want ErrConflict", err)
	}

	done, err := s.CreateScan(ctx, u.ID, store.NewScan{Kind: store.KindToolsentry, Input: json.RawMessage(`[]`)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimScan(ctx, done.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.FailScan(ctx, done.ID, "boom"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CancelScan(ctx, u.ID, done.ID); !errors.Is(err, store.ErrConflict) {
		t.Errorf("cancel finished scan: got %v, want ErrConflict", err)
	}
}

func TestPurgeFinished(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	u := newUser(t, s, "purge@example.com")
	input := json.RawMessage(`{}`)

	done, _ := s.CreateScan(ctx, u.ID, store.NewScan{Kind: store.KindToolsentry, Input: input})
	if _, err := s.ClaimScan(ctx, done.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteScan(ctx, done.ID, json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	canceled, _ := s.CreateScan(ctx, u.ID, store.NewScan{Kind: store.KindToolsentry, Input: input})
	if _, err := s.CancelScan(ctx, u.ID, canceled.ID); err != nil {
		t.Fatal(err)
	}
	queued, _ := s.CreateScan(ctx, u.ID, store.NewScan{Kind: store.KindToolsentry, Input: input})

	// A cutoff in the past keeps everything.
	if n, err := s.PurgeFinished(ctx, time.Now().Add(-time.Hour)); err != nil || n != 0 {
		t.Fatalf("purge with old cutoff: n=%d err=%v, want 0", n, err)
	}
	n, err := s.PurgeFinished(ctx, time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("purged %d scans, want the finished and the canceled one", n)
	}
	if _, err := s.GetScan(ctx, u.ID, queued.ID); err != nil {
		t.Errorf("queued scan was removed: %v", err)
	}
	if _, err := s.GetScan(ctx, u.ID, done.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("finished scan still there: %v", err)
	}
}

func TestCreateScanIdempotent(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	u := newUser(t, s, "dana@example.com")
	other := newUser(t, s, "other@example.com")
	input := json.RawMessage(`{"tools": []}`)
	hash := []byte("hash-a")

	first, created, err := s.CreateScanIdempotent(ctx, u.ID, store.NewScan{Kind: store.KindToolsentry, Input: input}, "key-1", hash)
	if err != nil || !created {
		t.Fatalf("first: created=%v err=%v", created, err)
	}
	again, created, err := s.CreateScanIdempotent(ctx, u.ID, store.NewScan{Kind: store.KindToolsentry, Input: input}, "key-1", hash)
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("replay: id=%v created=%v err=%v, want %v", again.ID, created, err, first.ID)
	}

	if _, _, err := s.CreateScanIdempotent(ctx, u.ID, store.NewScan{Kind: store.KindToolsentry, Input: input}, "key-1", []byte("hash-b")); !errors.Is(err, store.ErrIdempotencyMismatch) {
		t.Errorf("different request: err = %v, want ErrIdempotencyMismatch", err)
	}

	// Keys are per user.
	theirs, created, err := s.CreateScanIdempotent(ctx, other.ID, store.NewScan{Kind: store.KindToolsentry, Input: input}, "key-1", hash)
	if err != nil || !created || theirs.ID == first.ID {
		t.Errorf("other user: id=%v created=%v err=%v", theirs.ID, created, err)
	}
}

func TestCreateScanIdempotentConcurrent(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	u := newUser(t, s, "dana@example.com")

	const n = 8
	ids := make(chan string, n)
	errs := make(chan error, n)
	var created atomic.Int32
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sc, ok, err := s.CreateScanIdempotent(ctx, u.ID, store.NewScan{Kind: store.KindToolsentry, Input: json.RawMessage(`[]`)}, "same", []byte("h"))
			if err != nil {
				errs <- err
				return
			}
			if ok {
				created.Add(1)
			}
			ids <- sc.ID.String()
		}()
	}
	wg.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for id := range ids {
		seen[id] = true
	}
	if len(seen) != 1 || created.Load() != 1 {
		t.Fatalf("%d distinct scans, %d created; want 1 and 1", len(seen), created.Load())
	}
}

func TestDeleteScan(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	owner := newUser(t, s, "owner@example.com")
	other := newUser(t, s, "other@example.com")
	n := store.NewScan{Kind: store.KindToolsentry, Input: json.RawMessage(`[]`)}

	sc, _, err := s.CreateScanIdempotent(ctx, owner.ID, n, "key-1", []byte("hash"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteScan(ctx, owner.ID, sc.ID); !errors.Is(err, store.ErrConflict) {
		t.Errorf("delete queued: got %v, want ErrConflict", err)
	}
	if _, err := s.ClaimScan(ctx, sc.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteScan(ctx, owner.ID, sc.ID); !errors.Is(err, store.ErrConflict) {
		t.Errorf("delete running: got %v, want ErrConflict", err)
	}
	if err := s.CompleteScan(ctx, sc.ID, json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}

	if err := s.DeleteScan(ctx, other.ID, sc.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("delete another user's scan: got %v, want ErrNotFound", err)
	}
	if err := s.DeleteScan(ctx, owner.ID, sc.ID); err != nil {
		t.Fatalf("delete finished: %v", err)
	}
	if err := s.DeleteScan(ctx, owner.ID, sc.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("second delete: got %v, want ErrNotFound", err)
	}

	again, created, err := s.CreateScanIdempotent(ctx, owner.ID, n, "key-1", []byte("hash"))
	if err != nil || !created || again.ID == sc.ID {
		t.Errorf("reusing the key after a delete: created %v, err %v, want a new scan", created, err)
	}
}

func TestCreateScanForDeletedUser(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	n := store.NewScan{Kind: store.KindToolsentry, Input: []byte(`{}`)}

	if _, err := s.CreateScan(ctx, uuid.New(), n); !errors.Is(err, store.ErrUserGone) {
		t.Errorf("got %v, want ErrUserGone", err)
	}
	if _, _, err := s.CreateScanIdempotent(ctx, uuid.New(), n, "key", []byte("hash")); !errors.Is(err, store.ErrUserGone) {
		t.Errorf("with a key: got %v, want ErrUserGone", err)
	}
}

func TestScanStatus(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	owner := newUser(t, s, "owner@example.com")
	other := newUser(t, s, "other@example.com")
	sc, err := s.CreateScan(ctx, owner.ID, store.NewScan{Kind: store.KindToolsentry, Input: json.RawMessage(`[]`)})
	if err != nil {
		t.Fatal(err)
	}

	expect := func(want store.Status, finished bool) {
		t.Helper()
		got, err := s.ScanStatus(ctx, owner.ID, sc.ID)
		if err != nil || got != want || got.Finished() != finished {
			t.Errorf("got %q (finished %v), %v; want %q (finished %v)", got, got.Finished(), err, want, finished)
		}
	}
	expect(store.StatusQueued, false)
	if _, err := s.ClaimScan(ctx, sc.ID); err != nil {
		t.Fatal(err)
	}
	expect(store.StatusRunning, false)
	if err := s.CompleteScan(ctx, sc.ID, json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	expect(store.StatusSucceeded, true)

	if _, err := s.ScanStatus(ctx, other.ID, sc.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another user's scan: got %v, want ErrNotFound", err)
	}
}
