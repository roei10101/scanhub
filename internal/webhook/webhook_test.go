package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

var testSecret = []byte("0123456789abcdef0123456789abcdef")

func newEvent(typ string, data any) Event {
	return Event{ID: uuid.NewString(), Type: typ, CreatedAt: time.Now().UTC(), Data: data}
}

func testSender() *Sender {
	return &Sender{Secret: testSecret, Client: NewClient(true), Backoff: time.Millisecond, Timeout: time.Second}
}

func TestSendDeliversSignedEvent(t *testing.T) {
	type payload struct {
		ScanID string `json:"scan_id"`
	}
	var got *http.Request
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		body, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	ev := newEvent("scan.finished", payload{ScanID: "abc"})
	if err := testSender().Send(context.Background(), srv.URL, ev); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if got.Method != http.MethodPost || got.Header.Get("Content-Type") != "application/json" {
		t.Errorf("request = %s %s", got.Method, got.Header.Get("Content-Type"))
	}
	if got.Header.Get(EventHeader) != "scan.finished" || got.Header.Get(DeliveryHeader) != ev.ID {
		t.Errorf("headers = %v", got.Header)
	}
	if err := Verify(testSecret, got.Header.Get(SignatureHeader), body, time.Now(), time.Minute); err != nil {
		t.Errorf("signature: %v", err)
	}
	var decoded struct {
		ID   string  `json:"id"`
		Type string  `json:"type"`
		Data payload `json:"data"`
	}
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.ID != ev.ID || decoded.Data.ScanID != "abc" {
		t.Errorf("body = %s", body)
	}
}

func TestSendSignsWithPreviousSecretDuringRotation(t *testing.T) {
	previous := []byte("previous secret, 32 bytes or more")
	var header string
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header = r.Header.Get(SignatureHeader)
		body, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	s := testSender()
	s.PreviousSecret = previous
	if err := s.Send(context.Background(), srv.URL, newEvent("scan.finished", nil)); err != nil {
		t.Fatalf("Send: %v", err)
	}
	for _, secret := range [][]byte{testSecret, previous} {
		if err := Verify(secret, header, body, time.Now(), time.Minute); err != nil {
			t.Errorf("Verify(%q): %v", secret, err)
		}
	}
}

func TestSendRetriesTransientFailures(t *testing.T) {
	var calls atomic.Int32
	deliveries := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deliveries[r.Header.Get(DeliveryHeader)] = true
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	if err := testSender().Send(context.Background(), srv.URL, newEvent("t", nil)); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if calls.Load() != 3 {
		t.Errorf("calls = %d, want 3", calls.Load())
	}
	if len(deliveries) != 1 {
		t.Errorf("retries used %d delivery IDs, want 1", len(deliveries))
	}
}

func TestSendGivesUp(t *testing.T) {
	cases := map[string]struct {
		status    int
		wantCalls int32
	}{
		"server error retried":   {http.StatusBadGateway, 3},
		"rate limit retried":     {http.StatusTooManyRequests, 3},
		"client error final":     {http.StatusNotFound, 1},
		"redirect not followed":  {http.StatusFound, 1},
		"unauthorized not retry": {http.StatusUnauthorized, 1},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				if tc.status == http.StatusFound {
					w.Header().Set("Location", "http://169.254.169.254/")
				}
				w.WriteHeader(tc.status)
			}))
			defer srv.Close()
			if err := testSender().Send(context.Background(), srv.URL, newEvent("t", nil)); err == nil {
				t.Fatal("Send succeeded")
			}
			if calls.Load() != tc.wantCalls {
				t.Errorf("calls = %d, want %d", calls.Load(), tc.wantCalls)
			}
		})
	}
}

func TestGuardRefusesPrivateAddresses(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer srv.Close()

	s := testSender()
	s.Client = NewClient(false)
	err := s.Send(context.Background(), srv.URL, newEvent("t", nil))
	if !errors.Is(err, ErrForbiddenAddress) {
		t.Fatalf("Send = %v, want ErrForbiddenAddress", err)
	}
	if calls.Load() != 0 {
		t.Errorf("guarded client reached the loopback server")
	}
}

func TestSendStopsWhenContextEnds(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	s := testSender()
	s.Backoff = time.Hour
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := s.Send(ctx, srv.URL, newEvent("t", nil))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Send = %v, want deadline exceeded", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("Send kept waiting after the context ended")
	}
}
