// Package e2e exercises the API, queue, worker and database together.
package e2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"

	"github.com/roei10101/scanhub/internal/api"
	"github.com/roei10101/scanhub/internal/auth"
	"github.com/roei10101/scanhub/internal/queue"
	"github.com/roei10101/scanhub/internal/scanner"
	"github.com/roei10101/scanhub/internal/store"
	"github.com/roei10101/scanhub/internal/testdb"
	"github.com/roei10101/scanhub/internal/webhook"
	"github.com/roei10101/scanhub/internal/worker"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// echoRunner stands in for a scanner: it returns its input wrapped in a
// result object.
type echoRunner struct{}

func (echoRunner) Validate(json.RawMessage) error { return nil }
func (echoRunner) Run(_ context.Context, in json.RawMessage) (json.RawMessage, error) {
	return json.RawMessage(`{"echo":` + string(in) + `}`), nil
}

type stack struct {
	t     *testing.T
	pool  *pgxpool.Pool
	queue *queue.Queue
	api   *httptest.Server
	token string
}

func newStack(t *testing.T) *stack {
	t.Helper()
	redisURL := os.Getenv("SCANHUB_TEST_REDIS_URL")
	if redisURL == "" {
		t.Skip("set SCANHUB_TEST_REDIS_URL to run end-to-end tests")
	}
	pool := testdb.New(t)
	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		t.Fatal(err)
	}
	rdb := redis.NewClient(opts)
	buf := make([]byte, 6)
	_, _ = rand.Read(buf)
	prefix := "e2e:" + hex.EncodeToString(buf)
	t.Cleanup(func() {
		keys, _ := rdb.Keys(context.Background(), prefix+":*").Result()
		if len(keys) > 0 {
			rdb.Del(context.Background(), keys...)
		}
		rdb.Close()
	})

	auth.BcryptCost = bcrypt.MinCost
	q := queue.New(rdb, prefix)
	srv := &api.Server{
		Store:         store.New(pool),
		Queue:         q,
		Cancels:       q,
		Tokens:        auth.NewTokens([]byte(strings.Repeat("e", 32)), time.Hour),
		Runners:       scanner.Registry{"toolsentry": echoRunner{}},
		MaxInputBytes: 1 << 16,
		Log:           quiet,
		// The receivers in these tests listen on loopback.
		Callbacks: api.CallbackPolicy{Enabled: true, AllowPrivate: true},
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	s := &stack{t: t, pool: pool, queue: q, api: ts}
	creds := `{"email": "e2e@example.com", "password": "correct horse battery"}`
	s.post("/v1/auth/register", creds, http.StatusCreated, nil)
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	s.post("/v1/auth/login", creds, http.StatusOK, &tok)
	s.token = tok.AccessToken
	return s
}

func (s *stack) request(method, path, body string, want int, out any) {
	s.t.Helper()
	req, _ := http.NewRequestWithContext(context.Background(), method, s.api.URL+path, bytes.NewBufferString(body))
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		s.t.Fatalf("%s %s: status %d, want %d: %s", method, path, resp.StatusCode, want, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			s.t.Fatal(err)
		}
	}
}

func (s *stack) post(path, body string, want int, out any) { s.request("POST", path, body, want, out) }

type scan struct {
	ID     string          `json:"id"`
	Status string          `json:"status"`
	Result json.RawMessage `json:"result"`
}

// waitFor polls a scan until it reaches a final status.
func (s *stack) waitFor(id string) scan {
	s.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var sc scan
		s.request("GET", "/v1/scans/"+id, "", http.StatusOK, &sc)
		if sc.Status == "succeeded" || sc.Status == "failed" {
			return sc
		}
		time.Sleep(50 * time.Millisecond)
	}
	s.t.Fatalf("scan %s did not finish in time", id)
	return scan{}
}

func (s *stack) startWorker(ctx context.Context, consumerID string) {
	w := &worker.Worker{
		Store:       store.New(s.pool),
		Consumer:    s.queue.Consumer(consumerID),
		Queue:       s.queue,
		Runners:     scanner.Registry{"toolsentry": echoRunner{}},
		Concurrency: 2,
		ScanTimeout: 5 * time.Second,
		PollTimeout: 100 * time.Millisecond,
		Log:         quiet,
		Notifier:    &webhook.Sender{Secret: callbackSecret, Client: webhook.NewClient(true)},
	}
	go w.Run(ctx)
}

var callbackSecret = []byte(strings.Repeat("c", 32))

func TestSubmitAndComplete(t *testing.T) {
	s := newStack(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.startWorker(ctx, "w1")

	var created scan
	s.post("/v1/scans", `{"kind": "toolsentry", "input": {"document": []}}`, http.StatusAccepted, &created)

	done := s.waitFor(created.ID)
	if done.Status != "succeeded" || !strings.Contains(string(done.Result), `"echo"`) {
		t.Errorf("scan ended as %s with result %s", done.Status, done.Result)
	}
}

func TestCallbackAnnouncesFinishedScan(t *testing.T) {
	s := newStack(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.startWorker(ctx, "w1")

	type delivery struct {
		sig  string
		body []byte
	}
	got := make(chan delivery, 1)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- delivery{r.Header.Get(webhook.SignatureHeader), body}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer receiver.Close()

	var created scan
	s.post("/v1/scans", `{"kind": "toolsentry", "input": {"document": []}, "callback_url": "`+receiver.URL+`/hook"}`,
		http.StatusAccepted, &created)

	var d delivery
	select {
	case d = <-got:
	case <-time.After(10 * time.Second):
		t.Fatal("no callback within 10s")
	}
	if err := webhook.Verify(callbackSecret, d.sig, d.body, time.Now(), time.Minute); err != nil {
		t.Fatalf("signature: %v", err)
	}
	var ev struct {
		Type string `json:"type"`
		Data struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal(d.body, &ev); err != nil {
		t.Fatal(err)
	}
	if ev.Type != "scan.finished" || ev.Data.ID != created.ID || ev.Data.Status != "succeeded" {
		t.Errorf("event = %s", d.body)
	}
	// The callback goes out after the result is stored, so the scan
	// must already read as finished.
	var now scan
	s.request("GET", "/v1/scans/"+created.ID, "", http.StatusOK, &now)
	if now.Status != "succeeded" {
		t.Errorf("scan is %s when its callback arrived", now.Status)
	}
}

// TestCallbackSurvivesCrashedWorker simulates a worker that stored the
// outcome of a scan and died before it could send the callback.
func TestCallbackSurvivesCrashedWorker(t *testing.T) {
	s := newStack(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	got := make(chan string, 1)
	receiver := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got <- r.Header.Get(webhook.EventHeader)
	}))
	defer receiver.Close()

	var created scan
	s.post("/v1/scans", `{"kind": "toolsentry", "input": {"document": []}, "callback_url": "`+receiver.URL+`"}`,
		http.StatusAccepted, &created)
	st, id := store.New(s.pool), uuid.MustParse(created.ID)
	if _, err := st.ClaimScan(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteScan(ctx, id, json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}

	s.startWorker(ctx, "w2")
	select {
	case event := <-got:
		if event != "scan.finished" {
			t.Errorf("event = %q", event)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the new worker did not send the callback")
	}
}

// TestRedeliverSendsTheSameEvent asks for a callback that was given up.
func TestRedeliverSendsTheSameEvent(t *testing.T) {
	s := newStack(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	got := make(chan string, 1)
	receiver := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got <- r.Header.Get(webhook.DeliveryHeader)
	}))
	defer receiver.Close()

	var created scan
	s.post("/v1/scans", `{"kind": "toolsentry", "input": {"document": []}, "callback_url": "`+receiver.URL+`"}`,
		http.StatusAccepted, &created)
	st, id := store.New(s.pool), uuid.MustParse(created.ID)
	if _, err := st.ClaimScan(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteScan(ctx, id, json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishCallback(ctx, id); err != nil {
		t.Fatal(err)
	}

	s.post("/v1/scans/"+created.ID+"/redeliver", "", http.StatusAccepted, nil)
	s.startWorker(ctx, "w1")
	select {
	case delivery := <-got:
		if want := uuid.NewSHA1(id, []byte("scan.finished")).String(); delivery != want {
			t.Errorf("delivery ID = %q, want %q as for the first delivery", delivery, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the callback was not sent again")
	}
}

// TestRecoversJobFromCrashedWorker simulates a worker that took a job
// and died: the job sits in its processing list, its scan row says
// running, and there is no heartbeat. Recovery must reset the row and
// hand the job to a live worker.
func TestRecoversJobFromCrashedWorker(t *testing.T) {
	s := newStack(t)
	ctx := context.Background()

	var created scan
	s.post("/v1/scans", `{"kind": "toolsentry", "input": {"document": []}}`, http.StatusAccepted, &created)

	crashed := s.queue.Consumer("crashed")
	id, err := crashed.Dequeue(ctx, time.Second)
	if err != nil || id != created.ID {
		t.Fatalf("dequeue: %q, %v", id, err)
	}
	st := store.New(s.pool)
	if _, err := st.ClaimScan(ctx, mustUUID(t, id)); err != nil {
		t.Fatal(err)
	}

	moved, err := s.queue.RecoverStale(ctx, func(ctx context.Context, id string) error {
		return st.RequeueScan(ctx, mustUUID(t, id))
	})
	if err != nil || moved != 1 {
		t.Fatalf("recover: moved %d, err %v", moved, err)
	}

	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.startWorker(wctx, "survivor")
	if done := s.waitFor(created.ID); done.Status != "succeeded" {
		t.Errorf("recovered scan ended as %s", done.Status)
	}
}

// blockingRunner stands in for a scanner that hangs until its context
// is canceled, the way the real runners kill a scanner process.
type blockingRunner struct{ started, stopped chan struct{} }

func (blockingRunner) Validate(json.RawMessage) error { return nil }
func (r blockingRunner) Run(ctx context.Context, _ json.RawMessage) (json.RawMessage, error) {
	close(r.started)
	<-ctx.Done()
	close(r.stopped)
	return nil, scanner.Permanent(ctx.Err())
}

func TestCancelStopsRunningScan(t *testing.T) {
	s := newStack(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	runner := blockingRunner{started: make(chan struct{}), stopped: make(chan struct{})}
	w := &worker.Worker{
		Store:       store.New(s.pool),
		Consumer:    s.queue.Consumer("w-cancel"),
		Queue:       s.queue,
		Runners:     scanner.Registry{"toolsentry": runner},
		Concurrency: 1,
		ScanTimeout: time.Minute,
		PollTimeout: 100 * time.Millisecond,
		Log:         quiet,
	}
	cancels, err := s.queue.ListenCancels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer cancels.Close()
	go cancels.Run(ctx, func(id string) { w.Cancel(id) })
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()

	var sc scan
	s.post("/v1/scans", `{"kind": "toolsentry", "input": {}}`, http.StatusAccepted, &sc)
	select {
	case <-runner.started:
	case <-time.After(10 * time.Second):
		t.Fatal("scan never started")
	}

	var got scan
	s.post("/v1/scans/"+sc.ID+"/cancel", "", http.StatusOK, &got)
	if got.Status != "canceled" {
		t.Fatalf("cancel returned status %s", got.Status)
	}

	// The worker stops the attempt long before the one-minute timeout.
	select {
	case <-runner.stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("scanner kept running after the cancel")
	}
	// Run returns only once the attempt is fully handled.
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not finish handling the canceled attempt")
	}
	s.request("GET", "/v1/scans/"+sc.ID, "", http.StatusOK, &got)
	if got.Status != "canceled" {
		t.Errorf("scan is %s after the worker stopped, want canceled", got.Status)
	}
}
