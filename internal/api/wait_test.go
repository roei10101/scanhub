package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/roei10101/scanhub/internal/store"
)

func TestGetScanWaitValidation(t *testing.T) {
	ts := newTestServer(t)
	dana := ts.signup("dana@example.com")
	var sc scanResponse
	ts.do("POST", "/v1/scans", dana, toolsentryScan, &sc)
	path := "/v1/scans/" + sc.ID.String()

	for query, want := range map[string]int{
		"?wait=0":   http.StatusOK,
		"?wait=":    http.StatusBadRequest,
		"?wait=-1":  http.StatusBadRequest,
		"?wait=21":  http.StatusBadRequest,
		"?wait=5s":  http.StatusBadRequest,
		"?wait=1.5": http.StatusBadRequest,
	} {
		if c := ts.do("GET", path+query, dana, nil, nil); c != want {
			t.Errorf("%s: status %d, want %d", query, c, want)
		}
	}
}

func TestGetScanWaitsForTheResult(t *testing.T) {
	ts := newTestServer(t)
	dana := ts.signup("dana@example.com")
	var sc scanResponse
	ts.do("POST", "/v1/scans", dana, toolsentryScan, &sc)
	ctx := context.Background()
	if _, err := ts.store.ClaimScan(ctx, sc.ID); err != nil {
		t.Fatal(err)
	}

	stored := make(chan error, 1)
	time.AfterFunc(300*time.Millisecond, func() {
		stored <- ts.store.CompleteScan(ctx, sc.ID, json.RawMessage(`{"ok": true}`))
	})
	start := time.Now()
	var got scanResponse
	c := ts.do("GET", "/v1/scans/"+sc.ID.String()+"?wait=20", dana, nil, &got)
	if err := <-stored; err != nil {
		t.Fatal(err)
	}
	if c != http.StatusOK || got.Status != store.StatusSucceeded || string(got.Result) != `{"ok":true}` {
		t.Errorf("status %d, scan %s with result %s", c, got.Status, got.Result)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("answered after %v, long after the scan finished", d)
	}
}

func TestGetScanWaitRunsOut(t *testing.T) {
	ts := newTestServer(t)
	dana := ts.signup("dana@example.com")
	var sc, got scanResponse
	ts.do("POST", "/v1/scans", dana, toolsentryScan, &sc)

	start := time.Now()
	c := ts.do("GET", "/v1/scans/"+sc.ID.String()+"?wait=1", dana, nil, &got)
	if c != http.StatusOK || got.Status != store.StatusQueued {
		t.Errorf("status %d, scan %s, want 200 and queued", c, got.Status)
	}
	if d := time.Since(start); d < time.Second {
		t.Errorf("answered after %v, before the wait was over", d)
	}
}

// TestGetScanDoesNotWait covers the cases that must answer at once even
// though the scan is unfinished or missing.
func TestGetScanDoesNotWait(t *testing.T) {
	ts := newTestServer(t)
	dana := ts.signup("dana@example.com")
	eve := ts.signup("eve@example.com")
	var sc scanResponse
	ts.do("POST", "/v1/scans", dana, toolsentryScan, &sc)
	path := "/v1/scans/" + sc.ID.String() + "?wait=20"

	atOnce := func(name, token string, want int) {
		t.Helper()
		start := time.Now()
		if c := ts.do("GET", path, token, nil, nil); c != want {
			t.Errorf("%s: status %d, want %d", name, c, want)
		}
		if d := time.Since(start); d > 10*time.Second {
			t.Errorf("%s: answered after %v", name, d)
		}
	}

	atOnce("another user", eve, http.StatusNotFound)

	ts.srv.waiting.Store(maxWaiting)
	atOnce("too many waiting", dana, http.StatusOK)
	if n := ts.srv.waiting.Load(); n != maxWaiting {
		t.Errorf("waiting = %d after the request, want %d", n, maxWaiting)
	}
	ts.srv.waiting.Store(0)

	draining := make(chan struct{})
	ts.srv.Draining = draining
	time.AfterFunc(100*time.Millisecond, func() { close(draining) })
	atOnce("shutting down", dana, http.StatusOK)
}

func TestGetScanWaitStopsWhenClientLeaves(t *testing.T) {
	ts := newTestServer(t)
	dana := ts.signup("dana@example.com")
	var sc scanResponse
	ts.do("POST", "/v1/scans", dana, toolsentryScan, &sc)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/scans/"+sc.ID.String()+"?wait=20", nil)
	r.Header.Set("Authorization", "Bearer "+dana)
	rec := httptest.NewRecorder()
	start := time.Now()
	ts.h.ServeHTTP(rec, r)
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("kept waiting for %v after the client left", d)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("wrote %q to a client that left", rec.Body.String())
	}
}
