package worker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/roei10101/scanhub/internal/scanner"
	"github.com/roei10101/scanhub/internal/store"
	"github.com/roei10101/scanhub/internal/webhook"
)

type sent struct {
	url string
	ev  webhook.Event
}

type recordingNotifier struct {
	mu   sync.Mutex
	sent []sent
}

func (n *recordingNotifier) Send(_ context.Context, url string, ev webhook.Event) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.sent = append(n.sent, sent{url, ev})
	return nil
}

func (f *fakeStore) addWithCallback(url string) uuid.UUID {
	id := f.add(store.StatusQueued)
	f.mu.Lock()
	f.scans[id].CallbackURL = url
	f.mu.Unlock()
	return id
}

const hook = "https://hooks.example.com/scanhub"

func TestCallbackSentWhenScanFinishes(t *testing.T) {
	cases := map[string]struct {
		run        func() (json.RawMessage, error)
		wantStatus store.Status
		wantError  string
	}{
		"succeeded": {func() (json.RawMessage, error) { return json.RawMessage(`{}`), nil }, store.StatusSucceeded, ""},
		"failed": {func() (json.RawMessage, error) {
			return nil, scanner.Permanent(errors.New("bad input"))
		}, store.StatusFailed, "bad input"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			st, q, n := newFakeStore(), newChanQueue(), &recordingNotifier{}
			id := st.addWithCallback(hook)
			w := newWorker(st, q, runnerFunc(func(context.Context, json.RawMessage) (json.RawMessage, error) { return tc.run() }))
			w.Notifier = n

			w.Process(context.Background(), id.String())
			w.WaitCallbacks()

			if len(n.sent) != 1 {
				t.Fatalf("sent %d callbacks, want 1", len(n.sent))
			}
			got := n.sent[0]
			data, ok := got.ev.Data.(FinishedScan)
			if got.url != hook || got.ev.Type != EventScanFinished || !ok {
				t.Fatalf("sent %+v", got)
			}
			if data.ID != id.String() || data.Status != tc.wantStatus || data.Error != tc.wantError || data.Attempts != 1 {
				t.Errorf("data = %+v", data)
			}
		})
	}
}

func TestCallbackOnlyForFinalOutcome(t *testing.T) {
	st, q, n := newFakeStore(), newChanQueue(), &recordingNotifier{}
	id := st.addWithCallback(hook)
	w := newWorker(st, q, runnerFunc(func(context.Context, json.RawMessage) (json.RawMessage, error) {
		return nil, errors.New("connection refused")
	}))
	w.Notifier = n

	w.Process(context.Background(), id.String())
	for len(q.jobs) > 0 {
		w.WaitCallbacks()
		if len(n.sent) != 0 {
			t.Fatalf("callback sent for a retried attempt")
		}
		w.Process(context.Background(), <-q.jobs)
	}
	w.WaitCallbacks()
	if len(n.sent) != 1 || n.sent[0].ev.Data.(FinishedScan).Attempts != MaxAttempts {
		t.Errorf("sent %+v, want one callback after the last attempt", n.sent)
	}
}

func TestNoCallbackWithoutURLOrWhenCanceled(t *testing.T) {
	st, q, n := newFakeStore(), newChanQueue(), &recordingNotifier{}
	plain := st.add(store.StatusQueued)
	canceled := st.addWithCallback(hook)
	w := newWorker(st, q, runnerFunc(func(context.Context, json.RawMessage) (json.RawMessage, error) {
		return json.RawMessage(`{}`), nil
	}))
	w.Notifier = n

	w.Process(context.Background(), plain.String())
	st.mu.Lock()
	st.scans[canceled].Status = store.StatusCanceled
	st.mu.Unlock()
	w.Process(context.Background(), canceled.String())
	w.WaitCallbacks()

	if len(n.sent) != 0 {
		t.Errorf("sent %+v, want none", n.sent)
	}
}

type failingNotifier struct{}

func (failingNotifier) Send(context.Context, string, webhook.Event) error {
	return errors.New("callback answered 500")
}

func TestCallbackEndsWhetherOrNotItArrives(t *testing.T) {
	for name, n := range map[string]Notifier{"delivered": &recordingNotifier{}, "given up": failingNotifier{}} {
		t.Run(name, func(t *testing.T) {
			st, q := newFakeStore(), newChanQueue()
			id := st.addWithCallback(hook)
			w := newWorker(st, q, runnerFunc(func(context.Context, json.RawMessage) (json.RawMessage, error) {
				return json.RawMessage(`{}`), nil
			}))
			w.Notifier = n

			w.Process(context.Background(), id.String())
			w.WaitCallbacks()

			if len(st.ended) != 1 || st.ended[0] != id {
				t.Errorf("ended callbacks = %v, want %v", st.ended, id)
			}
		})
	}
}

func TestRunSendsCallbacksLeftByAnotherWorker(t *testing.T) {
	st, n := newFakeStore(), &recordingNotifier{}
	id := st.addWithCallback(hook)
	ctx := context.Background()
	if _, err := st.ClaimScan(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := st.CompleteScan(ctx, id, json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}

	w := newWorker(st, newChanQueue(), nil)
	w.Notifier = n
	ctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	w.Run(ctx)

	if len(n.sent) != 1 || n.sent[0].ev.Data.(FinishedScan).ID != id.String() {
		t.Errorf("sent %+v, want the callback of %s", n.sent, id)
	}
}

func TestSameScanGivesTheSameEvent(t *testing.T) {
	c := store.Callback{ScanID: uuid.New(), Status: store.StatusSucceeded, FinishedAt: time.Now()}
	first, again := finishedEvent(c), finishedEvent(c)
	if first != again {
		t.Errorf("events differ: %+v and %+v", first, again)
	}
	c.ScanID = uuid.New()
	if other := finishedEvent(c); other.ID == first.ID {
		t.Errorf("two scans share the delivery ID %s", other.ID)
	}
}

func TestCallbackDeliveredSignedOverHTTP(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	type delivery struct {
		header http.Header
		body   []byte
	}
	got := make(chan delivery, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- delivery{r.Header, body}
	}))
	defer srv.Close()

	st, q := newFakeStore(), newChanQueue()
	id := st.addWithCallback(srv.URL + "/hook?token=s3cret")
	w := newWorker(st, q, runnerFunc(func(context.Context, json.RawMessage) (json.RawMessage, error) {
		return json.RawMessage(`{"findings":[]}`), nil
	}))
	w.Notifier = &webhook.Sender{Secret: secret, Client: webhook.NewClient(true)}

	w.Process(context.Background(), id.String())
	w.WaitCallbacks()

	d := <-got
	if err := webhook.Verify(secret, d.header.Get(webhook.SignatureHeader), d.body, time.Now(), time.Minute); err != nil {
		t.Fatalf("signature: %v", err)
	}
	var ev struct {
		Type string       `json:"type"`
		Data FinishedScan `json:"data"`
	}
	if err := json.Unmarshal(d.body, &ev); err != nil {
		t.Fatal(err)
	}
	if ev.Type != EventScanFinished || ev.Data.ID != id.String() || ev.Data.Status != store.StatusSucceeded {
		t.Errorf("body = %s", d.body)
	}
}

func TestWithoutURLHidesTheCallbackURL(t *testing.T) {
	err := withoutURL(&url.Error{Op: "Post", URL: "https://hooks.example.com/hook?token=s3cret", Err: errors.New("connection refused")})
	if got := err.Error(); got != `Post: connection refused` {
		t.Errorf("withoutURL = %q", got)
	}
}
