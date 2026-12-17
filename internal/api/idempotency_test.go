package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// postScan sends POST /v1/scans with an optional Idempotency-Key.
func (ts *testServer) postScan(token, key, body string) *httptest.ResponseRecorder {
	ts.t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/v1/scans", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	ts.h.ServeHTTP(rec, r)
	return rec
}

func respScanID(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var sc scanResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &sc); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return sc.ID.String()
}

func TestIdempotentCreateReplays(t *testing.T) {
	ts := newTestServer(t)
	tok := ts.signup("dana@example.com")
	body := `{"kind": "toolsentry", "input": {"document": []}}`

	first := ts.postScan(tok, "retry-1", body)
	if first.Code != http.StatusAccepted || first.Header().Get("Idempotent-Replayed") != "" {
		t.Fatalf("first: %d %v", first.Code, first.Header())
	}
	// Same request, different whitespace: still a retry.
	again := ts.postScan(tok, "retry-1", `{"kind":"toolsentry","input":{"document":[]}}`)
	if again.Code != http.StatusOK || again.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("replay: %d %v %s", again.Code, again.Header(), again.Body)
	}
	if respScanID(t, again) != respScanID(t, first) || again.Header().Get("Location") != first.Header().Get("Location") {
		t.Errorf("replay returned another scan")
	}
	if len(ts.queue.ids) != 1 {
		t.Errorf("queued %d jobs, want 1", len(ts.queue.ids))
	}

	// Without a key every request is a new scan.
	ts.postScan(tok, "", body)
	ts.postScan(tok, "", body)
	if len(ts.queue.ids) != 3 {
		t.Errorf("queued %d jobs, want 3", len(ts.queue.ids))
	}
}

func TestIdempotencyKeyReusedWithAnotherBody(t *testing.T) {
	ts := newTestServer(t)
	tok := ts.signup("dana@example.com")
	ts.postScan(tok, "k", `{"kind": "toolsentry", "input": {"document": []}}`)
	rec := ts.postScan(tok, "k", `{"kind": "toolsentry", "input": {"document": [{"name": "x", "description": "y"}]}}`)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "different request") {
		t.Fatalf("status %d body %s", rec.Code, rec.Body)
	}
}

func TestIdempotencyKeysArePerUser(t *testing.T) {
	ts := newTestServer(t)
	body := `{"kind": "toolsentry", "input": {"document": []}}`
	a := ts.postScan(ts.signup("a@example.com"), "shared", body)
	b := ts.postScan(ts.signup("b@example.com"), "shared", body)
	if a.Code != http.StatusAccepted || b.Code != http.StatusAccepted || respScanID(t, a) == respScanID(t, b) {
		t.Fatalf("a=%d b=%d", a.Code, b.Code)
	}
}

func TestInvalidIdempotencyKey(t *testing.T) {
	ts := newTestServer(t)
	tok := ts.signup("dana@example.com")
	body := `{"kind": "toolsentry", "input": {"document": []}}`
	for name, key := range map[string]string{
		"too long":  strings.Repeat("k", maxIdempotencyKey+1),
		"space":     "two words",
		"non-ascii": "ключ",
	} {
		if rec := ts.postScan(tok, key, body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", name, rec.Code)
		}
	}
	if len(ts.queue.ids) != 0 {
		t.Errorf("invalid keys queued jobs: %v", ts.queue.ids)
	}
}

func TestRetryAfterQueueOutageStartsNewScan(t *testing.T) {
	ts := newTestServer(t)
	tok := ts.signup("dana@example.com")
	body := `{"kind": "toolsentry", "input": {"document": []}}`

	ts.queue.fail = errors.New("redis: connection refused")
	if rec := ts.postScan(tok, "k", body); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", rec.Code)
	}
	ts.queue.fail = nil
	rec := ts.postScan(tok, "k", body)
	if rec.Code != http.StatusAccepted || len(ts.queue.ids) != 1 {
		t.Fatalf("retry: status %d, queued %v", rec.Code, ts.queue.ids)
	}
}
