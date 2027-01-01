package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/roei10101/scanhub/internal/metrics"
	"github.com/roei10101/scanhub/internal/queue"
	"github.com/roei10101/scanhub/internal/scanner"
	"github.com/roei10101/scanhub/internal/store"
)

// fakeStore keeps scans in memory and follows the same state rules as
// the real store.
type fakeStore struct {
	mu    sync.Mutex
	scans map[uuid.UUID]*store.Scan
	// due holds the scans whose callback is waiting to be claimed.
	due map[uuid.UUID]bool
	// ended lists the scans whose callback needs no further delivery.
	ended []uuid.UUID
	// postponed maps scans to the delay until their callback is due again.
	postponed map[uuid.UUID]time.Duration
}

func newFakeStore() *fakeStore {
	return &fakeStore{scans: map[uuid.UUID]*store.Scan{}, due: map[uuid.UUID]bool{}, postponed: map[uuid.UUID]time.Duration{}}
}

func (f *fakeStore) add(status store.Status) uuid.UUID {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := uuid.New()
	f.scans[id] = &store.Scan{ID: id, Kind: store.KindToolsentry, Status: status, Input: json.RawMessage(`{}`)}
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
		f.finished(s)
	}
	return err
}

func (f *fakeStore) FailScan(_ context.Context, id uuid.UUID, msg string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, err := f.transition(id, store.StatusRunning, store.StatusFailed)
	if err == nil {
		s.Error = msg
		f.finished(s)
	}
	return err
}

func (f *fakeStore) RequeueScan(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, err := f.transition(id, store.StatusRunning, store.StatusQueued)
	return err
}

func (f *fakeStore) finished(s *store.Scan) {
	now := time.Now()
	s.FinishedAt = &now
	if s.CallbackURL != "" {
		f.due[s.ID] = true
	}
}

func (f *fakeStore) ClaimCallbacks(context.Context, time.Duration, int) ([]store.Callback, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []store.Callback
	for id := range f.due {
		s := f.scans[id]
		out = append(out, store.Callback{
			URL: s.CallbackURL, ScanID: id, Kind: s.Kind, Status: s.Status,
			Error: s.Error, Attempts: s.Attempts, FinishedAt: *s.FinishedAt,
		})
	}
	clear(f.due)
	return out, nil
}

func (f *fakeStore) FinishCallback(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ended = append(f.ended, id)
	return nil
}

func (f *fakeStore) PostponeCallback(_ context.Context, id uuid.UUID, delay time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.postponed[id] = delay
	return nil
}

// chanQueue is an in-memory queue and consumer. Delayed jobs are
// delivered right away; their due times are recorded for assertions.
type chanQueue struct {
	jobs  chan string
	mu    sync.Mutex
	acked []string
	dueAt []time.Time
}

func newChanQueue() *chanQueue { return &chanQueue{jobs: make(chan string, 16)} }

func (q *chanQueue) Enqueue(_ context.Context, id string) error { q.jobs <- id; return nil }

func (q *chanQueue) EnqueueAt(ctx context.Context, id string, at time.Time) error {
	q.mu.Lock()
	q.dueAt = append(q.dueAt, at)
	q.mu.Unlock()
	return q.Enqueue(ctx, id)
}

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
	id := st.add(store.StatusQueued)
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
	id := st.add(store.StatusQueued)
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
	id := st.add(store.StatusQueued)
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

func TestProcessBacksOffBeforeRetry(t *testing.T) {
	st, q := newFakeStore(), newChanQueue()
	id := st.add(store.StatusQueued)
	w := newWorker(st, q, runnerFunc(func(context.Context, json.RawMessage) (json.RawMessage, error) {
		return nil, errors.New("connection refused")
	}))
	w.Retry = Backoff{Base: time.Minute, Max: time.Hour}

	before := time.Now()
	w.Process(context.Background(), id.String())
	w.Process(context.Background(), <-q.jobs)

	if len(q.dueAt) != 2 {
		t.Fatalf("scheduled %d retries, want 2", len(q.dueAt))
	}
	// Attempt 1 waits 30s-1m, attempt 2 waits 1m-2m.
	if wait := q.dueAt[0].Sub(before); wait < 30*time.Second || wait > time.Minute+time.Second {
		t.Errorf("first retry due in %v", wait)
	}
	if wait := q.dueAt[1].Sub(before); wait < time.Minute || wait > 2*time.Minute+time.Second {
		t.Errorf("second retry due in %v", wait)
	}
	if got := st.get(id); got.Status != store.StatusQueued {
		t.Errorf("scan is %s while waiting for its retry, want queued", got.Status)
	}
}

func TestProcessSkipsCanceledScan(t *testing.T) {
	st, q := newFakeStore(), newChanQueue()
	id := st.add(store.StatusCanceled)
	w := newWorker(st, q, runnerFunc(func(context.Context, json.RawMessage) (json.RawMessage, error) {
		t.Error("runner called for a canceled scan")
		return nil, nil
	}))

	w.Process(context.Background(), id.String())

	if len(q.acked) != 1 {
		t.Error("skipped job was not acked")
	}
}

func TestProcessDropsScanCanceledMidAttempt(t *testing.T) {
	for _, tt := range []struct {
		name   string
		runErr error
	}{
		{"success", nil},
		{"permanent failure", scanner.Permanent(errors.New("bad input"))},
		{"transient failure", errors.New("connection refused")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			st, q := newFakeStore(), newChanQueue()
			id := st.add(store.StatusQueued)
			w := newWorker(st, q, runnerFunc(func(context.Context, json.RawMessage) (json.RawMessage, error) {
				// The user cancels while the scanner runs.
				st.mu.Lock()
				st.scans[id].Status = store.StatusCanceled
				st.mu.Unlock()
				return json.RawMessage(`{}`), tt.runErr
			}))

			w.Process(context.Background(), id.String())

			if got := st.get(id); got.Status != store.StatusCanceled {
				t.Errorf("scan is %s, want it to stay canceled", got.Status)
			}
			if len(q.acked) != 1 {
				t.Error("job was not acked, so it would sit on the processing list")
			}
			if len(q.jobs) != 0 {
				t.Error("a canceled scan was queued for a retry")
			}
		})
	}
}

func TestCancelStopsRunningAttempt(t *testing.T) {
	st, q := newFakeStore(), newChanQueue()
	id := st.add(store.StatusQueued)
	started := make(chan struct{})
	w := newWorker(st, q, runnerFunc(func(ctx context.Context, _ json.RawMessage) (json.RawMessage, error) {
		close(started)
		<-ctx.Done()
		return nil, scanner.Permanent(ctx.Err())
	}))
	w.ScanTimeout = time.Minute

	if w.Cancel(id.String()) {
		t.Error("Cancel reported a job that is not running")
	}

	done := make(chan struct{})
	go func() { w.Process(context.Background(), id.String()); close(done) }()
	<-started
	// What the API does: cancel the row, then tell the workers.
	st.mu.Lock()
	st.scans[id].Status = store.StatusCanceled
	st.mu.Unlock()
	if !w.Cancel(id.String()) {
		t.Fatal("Cancel did not find the running job")
	}

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("attempt kept running after Cancel")
	}
	if got := st.get(id); got.Status != store.StatusCanceled {
		t.Errorf("scan is %s, want canceled", got.Status)
	}
	if len(q.acked) != 1 {
		t.Error("canceled job was not acked")
	}
	if w.Cancel(id.String()) {
		t.Error("finished job is still registered as running")
	}
}

func TestStrayCancelDoesNotLeaveScanRunning(t *testing.T) {
	st, q := newFakeStore(), newChanQueue()
	id := st.add(store.StatusQueued)
	var w *Worker
	w = newWorker(st, q, runnerFunc(func(ctx context.Context, _ json.RawMessage) (json.RawMessage, error) {
		// A cancel message arrives but the row was never canceled.
		go w.Cancel(id.String())
		<-ctx.Done()
		return nil, ctx.Err()
	}))

	w.Process(context.Background(), id.String())

	got := st.get(id)
	if got.Status != store.StatusFailed {
		t.Errorf("scan is %s after a cancel the store never saw, want failed", got.Status)
	}
}

func TestRunStopsOnCancelAndFinishesInFlightScan(t *testing.T) {
	st, q := newFakeStore(), newChanQueue()
	id := st.add(store.StatusQueued)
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

func scrape(t *testing.T, m *metrics.Metrics) string {
	t.Helper()
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	return rec.Body.String()
}

func TestProcessRecordsMetrics(t *testing.T) {
	st, q := newFakeStore(), newChanQueue()
	w := newWorker(st, q, runnerFunc(func(context.Context, json.RawMessage) (json.RawMessage, error) {
		return nil, errors.New("connection refused")
	}))
	w.Metrics = metrics.New()

	w.Process(context.Background(), st.add(store.StatusQueued).String())
	for len(q.jobs) > 0 {
		w.Process(context.Background(), <-q.jobs)
	}

	out := scrape(t, w.Metrics)
	for _, want := range []string{
		`scanhub_scan_retries_total{kind="toolsentry"} 2`,
		`scanhub_scans_finished_total{kind="toolsentry",outcome="failed"} 1`,
		fmt.Sprintf(`scanhub_scan_duration_seconds_count{kind="toolsentry"} %d`, MaxAttempts),
	} {
		if !strings.Contains(out, want) {
			t.Errorf("metrics are missing %q", want)
		}
	}
	if strings.Contains(out, `outcome="succeeded"`) {
		t.Error("a scan that never succeeded was counted as succeeded")
	}
}
