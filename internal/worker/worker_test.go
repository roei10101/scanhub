package worker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/roei10101/scanhub/internal/queue"
	"github.com/roei10101/scanhub/internal/scanner"
	"github.com/roei10101/scanhub/internal/store"
)

// fakeStore keeps scans in memory and follows the same state rules as
// the real store.
type fakeStore struct {
	mu    sync.Mutex
	scans map[uuid.UUID]*store.Scan
}

func newFakeStore() *fakeStore { return &fakeStore{scans: map[uuid.UUID]*store.Scan{}} }

func (f *fakeStore) add(kind store.Kind, status store.Status) uuid.UUID {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := uuid.New()
	f.scans[id] = &store.Scan{ID: id, Kind: kind, Status: status, Input: json.RawMessage(`{}`)}
	return id
}

func (f *fakeStore) get(id uuid.UUID) store.Scan {
	f.mu.Lock()
	defer f.mu.Unlock()
	return *f.scans[id]
}

func (f *fakeStore) transition(id uuid.UUID, from, to store.Status) (*store.Scan, error) {
	s, ok := f.scans[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	if s.Status != from {
		return nil, store.ErrConflict
	}
	s.Status = to
	return s, nil
}

func (f *fakeStore) ClaimScan(_ context.Context, id uuid.UUID) (store.Scan, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, err := f.transition(id, store.StatusQueued, store.StatusRunning)
	if err != nil {
		return store.Scan{}, err
	}
	s.Attempts++
	return *s, nil
}

func (f *fakeStore) CompleteScan(_ context.Context, id uuid.UUID, result json.RawMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, err := f.transition(id, store.StatusRunning, store.StatusSucceeded)
	if err == nil {
		s.Result = result
	}
	return err
}

func (f *fakeStore) FailScan(_ context.Context, id uuid.UUID, msg string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, err := f.transition(id, store.StatusRunning, store.StatusFailed)
	if err == nil {
		s.Error = msg
	}
	return err
}

func (f *fakeStore) RequeueScan(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, err := f.transition(id, store.StatusRunning, store.StatusQueued)
	return err
}

// chanQueue is an in-memory queue and consumer.
type chanQueue struct {
	jobs  chan string
	mu    sync.Mutex
	acked []string
}

func newChanQueue() *chanQueue { return &chanQueue{jobs: make(chan string, 16)} }

func (q *chanQueue) Enqueue(_ context.Context, id string) error { q.jobs <- id; return nil }

func (q *chanQueue) Dequeue(ctx context.Context, timeout time.Duration) (string, error) {
	select {
	case id := <-q.jobs:
		return id, nil
	case <-time.After(timeout):
		return "", queue.ErrEmpty
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (q *chanQueue) Ack(_ context.Context, id string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.acked = append(q.acked, id)
	return nil
}

type runnerFunc func(ctx context.Context, in json.RawMessage) (json.RawMessage, error)

func (f runnerFunc) Validate(json.RawMessage) error { return nil }
func (f runnerFunc) Run(ctx context.Context, in json.RawMessage) (json.RawMessage, error) {
	return f(ctx, in)
}

func newWorker(st *fakeStore, q *chanQueue, r scanner.Runner) *Worker {
	return &Worker{
		Store: st, Consumer: q, Queue: q,
		Runners:     scanner.Registry{"toolsentry": r},
		Concurrency: 1, ScanTimeout: time.Second, PollTimeout: 20 * time.Millisecond,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func TestProcessSuccess(t *testing.T) {
	st, q := newFakeStore(), newChanQueue()
	id := st.add(store.KindToolsentry, store.StatusQueued)
	w := newWorker(st, q, runnerFunc(func(context.Context, json.RawMessage) (json.RawMessage, error) {
		return json.RawMessage(`{"findings":[]}`), nil
	}))

	w.Process(context.Background(), id.String())

	got := st.get(id)
	if got.Status != store.StatusSucceeded || string(got.Result) != `{"findings":[]}` {
		t.Errorf("scan = %+v", got)
	}
	if len(q.acked) != 1 {
		t.Errorf("acked %v, want the job acked once", q.acked)
	}
}

func TestProcessPermanentFailureIsNotRetried(t *testing.T) {
	st, q := newFakeStore(), newChanQueue()
	id := st.add(store.KindToolsentry, store.StatusQueued)
	w := newWorker(st, q, runnerFunc(func(context.Context, json.RawMessage) (json.RawMessage, error) {
		return nil, scanner.Permanent(errors.New("bad input"))
	}))

	w.Process(context.Background(), id.String())

	if got := st.get(id); got.Status != store.StatusFailed || got.Error != "bad input" || got.Attempts != 1 {
		t.Errorf("scan = %+v", got)
	}
	if len(q.jobs) != 0 {
		t.Error("permanent failure was re-enqueued")
	}
}

func TestProcessRetriesUpToMaxAttempts(t *testing.T) {
	st, q := newFakeStore(), newChanQueue()
	id := st.add(store.KindToolsentry, store.StatusQueued)
	calls := 0
	w := newWorker(st, q, runnerFunc(func(context.Context, json.RawMessage) (json.RawMessage, error) {
		calls++
		return nil, errors.New("connection refused")
	}))

	w.Process(context.Background(), id.String())
	for len(q.jobs) > 0 {
		w.Process(context.Background(), <-q.jobs)
	}

	if calls != MaxAttempts {
		t.Errorf("runner called %d times, want %d", calls, MaxAttempts)
	}
	if got := st.get(id); got.Status != store.StatusFailed {
		t.Errorf("status %s, want failed after the last attempt", got.Status)
	}
}

func TestProcessSkipsCanceledScan(t *testing.T) {
	st, q := newFakeStore(), newChanQueue()
	id := st.add(store.KindToolsentry, store.StatusCanceled)
	w := newWorker(st, q, runnerFunc(func(context.Context, json.RawMessage) (json.RawMessage, error) {
		t.Error("runner called for a canceled scan")
		return nil, nil
	}))

	w.Process(context.Background(), id.String())

	if len(q.acked) != 1 {
		t.Error("skipped job was not acked")
	}
}

func TestRunStopsOnCancelAndFinishesInFlightScan(t *testing.T) {
	st, q := newFakeStore(), newChanQueue()
	id := st.add(store.KindToolsentry, store.StatusQueued)
	started := make(chan struct{})
	w := newWorker(st, q, runnerFunc(func(ctx context.Context, _ json.RawMessage) (json.RawMessage, error) {
		close(started)
		time.Sleep(100 * time.Millisecond)
		return json.RawMessage(`{}`), ctx.Err()
	}))
	_ = q.Enqueue(context.Background(), id.String())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	<-started
	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if got := st.get(id); got.Status != store.StatusSucceeded {
		t.Errorf("in-flight scan ended as %s, want succeeded", got.Status)
	}
}
