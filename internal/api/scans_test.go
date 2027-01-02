package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/roei10101/scanhub/internal/store"
)

const toolsentryScan = `{"kind": "toolsentry", "input": {"document": [{"name": "add", "description": "Adds numbers"}]}}`

func TestScansRequireAuth(t *testing.T) {
	ts := newTestServer(t)
	for _, tok := range []string{"", "not-a-token"} {
		if c := ts.do("GET", "/v1/scans", tok, nil, nil); c != http.StatusUnauthorized {
			t.Errorf("token %q: status %d, want 401", tok, c)
		}
	}
}

func TestCreateScanQueuesJob(t *testing.T) {
	ts := newTestServer(t)
	tok := ts.signup("dana@example.com")

	var sc scanResponse
	if c := ts.do("POST", "/v1/scans", tok, toolsentryScan, &sc); c != http.StatusAccepted {
		t.Fatalf("status %d", c)
	}
	if sc.Status != store.StatusQueued || sc.Kind != store.KindToolsentry {
		t.Errorf("scan %+v", sc)
	}
	if len(ts.queue.ids) != 1 || ts.queue.ids[0] != sc.ID.String() {
		t.Errorf("queued %v, want [%s]", ts.queue.ids, sc.ID)
	}
}

func TestCreateScanValidation(t *testing.T) {
	ts := newTestServer(t)
	tok := ts.signup("dana@example.com")
	cases := []struct {
		name, body string
		want       int
	}{
		{"unknown kind", `{"kind": "nmap", "input": {}}`, http.StatusUnprocessableEntity},
		{"missing input", `{"kind": "toolsentry"}`, http.StatusUnprocessableEntity},
		{"invalid toolsentry input", `{"kind": "toolsentry", "input": {"document": "x"}}`, http.StatusUnprocessableEntity},
		{"invalid injecteval input", `{"kind": "injecteval", "input": {"model": "gpt"}}`, http.StatusUnprocessableEntity},
		{"too large", `{"kind": "toolsentry", "input": {"document": ["` + strings.Repeat("a", 70<<10) + `"]}}`, http.StatusBadRequest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ts.do("POST", "/v1/scans", tok, c.body, nil); got != c.want {
				t.Errorf("status %d, want %d", got, c.want)
			}
		})
	}
	if len(ts.queue.ids) != 0 {
		t.Errorf("invalid requests queued jobs: %v", ts.queue.ids)
	}
}

func TestCreateScanWhenQueueIsDown(t *testing.T) {
	ts := newTestServer(t)
	tok := ts.signup("dana@example.com")
	ts.queue.fail = errors.New("redis: connection refused")

	if c := ts.do("POST", "/v1/scans", tok, toolsentryScan, nil); c != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", c)
	}
	var list listScansResponse
	ts.do("GET", "/v1/scans", tok, nil, &list)
	if len(list.Scans) != 1 || list.Scans[0].Status != store.StatusFailed {
		t.Errorf("scan left behind as %+v, want one failed scan", list.Scans)
	}
}

func TestGetAndCancelScanAreScopedToOwner(t *testing.T) {
	ts := newTestServer(t)
	dana := ts.signup("dana@example.com")
	eve := ts.signup("eve@example.com")

	var sc scanResponse
	ts.do("POST", "/v1/scans", dana, toolsentryScan, &sc)
	path := "/v1/scans/" + sc.ID.String()

	if c := ts.do("GET", path, eve, nil, nil); c != http.StatusNotFound {
		t.Errorf("other user GET: %d, want 404", c)
	}
	if c := ts.do("POST", path+"/cancel", eve, nil, nil); c != http.StatusNotFound {
		t.Errorf("other user cancel: %d, want 404", c)
	}
	if c := ts.do("GET", "/v1/scans/not-a-uuid", dana, nil, nil); c != http.StatusNotFound {
		t.Errorf("malformed id: %d, want 404", c)
	}

	var got scanResponse
	if c := ts.do("POST", path+"/cancel", dana, nil, &got); c != http.StatusOK || got.Status != store.StatusCanceled {
		t.Errorf("cancel: status %d, scan %+v", c, got)
	}
	if c := ts.do("POST", path+"/cancel", dana, nil, nil); c != http.StatusConflict {
		t.Errorf("second cancel: %d, want 409", c)
	}
}

func TestCancelRunningScanNotifiesWorkers(t *testing.T) {
	ts := newTestServer(t)
	dana := ts.signup("dana@example.com")

	var sc scanResponse
	ts.do("POST", "/v1/scans", dana, toolsentryScan, &sc)
	if _, err := ts.store.ClaimScan(context.Background(), sc.ID); err != nil {
		t.Fatal(err)
	}

	var got scanResponse
	if c := ts.do("POST", "/v1/scans/"+sc.ID.String()+"/cancel", dana, nil, &got); c != http.StatusOK {
		t.Fatalf("cancel running scan: %d, want 200", c)
	}
	if got.Status != store.StatusCanceled {
		t.Errorf("status %s, want canceled", got.Status)
	}
	if len(ts.queue.canceled) != 1 || ts.queue.canceled[0] != sc.ID.String() {
		t.Errorf("published cancels %v, want [%s]", ts.queue.canceled, sc.ID)
	}
}

func TestCancelSucceedsWhenNotifyFails(t *testing.T) {
	ts := newTestServer(t)
	dana := ts.signup("dana@example.com")

	var sc scanResponse
	ts.do("POST", "/v1/scans", dana, toolsentryScan, &sc)
	ts.queue.fail = errors.New("redis down")

	var got scanResponse
	if c := ts.do("POST", "/v1/scans/"+sc.ID.String()+"/cancel", dana, nil, &got); c != http.StatusOK {
		t.Fatalf("cancel: %d, want 200 since the row is the record", c)
	}
	if got.Status != store.StatusCanceled {
		t.Errorf("status %s, want canceled", got.Status)
	}
}

func TestListScans(t *testing.T) {
	ts := newTestServer(t)
	tok := ts.signup("dana@example.com")
	for range 3 {
		ts.do("POST", "/v1/scans", tok, toolsentryScan, nil)
	}

	var page listScansResponse
	if c := ts.do("GET", "/v1/scans?limit=2", tok, nil, &page); c != http.StatusOK {
		t.Fatalf("status %d", c)
	}
	if len(page.Scans) != 2 || page.NextCursor == "" {
		t.Fatalf("first page: %d scans, cursor %q", len(page.Scans), page.NextCursor)
	}
	var rest listScansResponse
	ts.do("GET", "/v1/scans?limit=2&cursor="+page.NextCursor, tok, nil, &rest)
	if len(rest.Scans) != 1 || rest.NextCursor != "" {
		t.Errorf("second page: %d scans, cursor %q", len(rest.Scans), rest.NextCursor)
	}

	for _, q := range []string{"limit=0", "limit=101", "limit=x", "cursor=garbage"} {
		if c := ts.do("GET", "/v1/scans?"+q, tok, nil, nil); c != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", q, c)
		}
	}
}

func TestListScansFilters(t *testing.T) {
	ts := newTestServer(t)
	tok := ts.signup("dana@example.com")
	var first, second scanResponse
	ts.do("POST", "/v1/scans", tok, toolsentryScan, &first)
	ts.do("POST", "/v1/scans", tok, toolsentryScan, &second)
	if c := ts.do("POST", "/v1/scans/"+second.ID.String()+"/cancel", tok, nil, nil); c != http.StatusOK {
		t.Fatalf("cancel: %d", c)
	}

	tests := []struct {
		query string
		want  int
	}{
		{"status=queued", 1},
		{"status=canceled", 1},
		{"status=queued,canceled", 2},
		{"status=queued&status=canceled", 2},
		{"status=failed", 0},
		{"kind=toolsentry", 2},
		{"kind=injecteval", 0},
		{"kind=toolsentry&status=canceled", 1},
	}
	for _, tt := range tests {
		var page listScansResponse
		if c := ts.do("GET", "/v1/scans?"+tt.query, tok, nil, &page); c != http.StatusOK {
			t.Errorf("%s: status %d", tt.query, c)
			continue
		}
		if len(page.Scans) != tt.want {
			t.Errorf("%s: %d scans, want %d", tt.query, len(page.Scans), tt.want)
		}
	}

	for _, q := range []string{"status=done", "status=", "kind=nmap", "status=queued,bogus"} {
		if c := ts.do("GET", "/v1/scans?"+q, tok, nil, nil); c != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", q, c)
		}
	}
}

func TestListScansViews(t *testing.T) {
	ts := newTestServer(t)
	tok := ts.signup("dana@example.com")
	ts.do("POST", "/v1/scans", tok, toolsentryScan, nil)

	tests := []struct {
		query         string
		wantDocuments bool
	}{
		{"", true},
		{"?view=full", true},
		{"?view=summary", false},
	}
	for _, tt := range tests {
		var page struct {
			Scans []map[string]any `json:"scans"`
		}
		if c := ts.do("GET", "/v1/scans"+tt.query, tok, nil, &page); c != http.StatusOK {
			t.Fatalf("%q: status %d", tt.query, c)
		}
		if len(page.Scans) != 1 || page.Scans[0]["status"] != "queued" {
			t.Fatalf("%q: unexpected page %v", tt.query, page.Scans)
		}
		for _, key := range []string{"input", "result"} {
			if _, ok := page.Scans[0][key]; ok != tt.wantDocuments {
				t.Errorf("%q: %s present = %v, want %v", tt.query, key, ok, tt.wantDocuments)
			}
		}
	}

	for _, q := range []string{"view=", "view=short"} {
		if c := ts.do("GET", "/v1/scans?"+q, tok, nil, nil); c != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", q, c)
		}
	}
}

func TestCreateScanCallbackURL(t *testing.T) {
	const hook = "https://hooks.example.com/scanhub"
	withHook := func(url string) string {
		return `{"kind": "toolsentry", "input": {"document": []}, "callback_url": "` + url + `"}`
	}

	t.Run("rejected when callbacks are off", func(t *testing.T) {
		ts := newTestServer(t)
		tok := ts.signup("dana@example.com")
		if c := ts.do("POST", "/v1/scans", tok, withHook(hook), nil); c != http.StatusUnprocessableEntity {
			t.Errorf("status %d, want 422", c)
		}
		if len(ts.queue.ids) != 0 {
			t.Errorf("queued %v", ts.queue.ids)
		}
	})

	ts := newTestServer(t)
	ts.srv.Callbacks = CallbackPolicy{Enabled: true}
	ts.h = ts.srv.Handler()
	tok := ts.signup("dana@example.com")

	for _, bad := range []string{"http://hooks.example.com/", "https://127.0.0.1/", "https://169.254.169.254/", "not a url"} {
		if c := ts.do("POST", "/v1/scans", tok, withHook(bad), nil); c != http.StatusUnprocessableEntity {
			t.Errorf("callback_url %q: status %d, want 422", bad, c)
		}
	}

	var sc scanResponse
	if c := ts.do("POST", "/v1/scans", tok, withHook(hook), &sc); c != http.StatusAccepted {
		t.Fatalf("status %d", c)
	}
	if sc.CallbackURL != hook {
		t.Errorf("callback_url = %q, want %q", sc.CallbackURL, hook)
	}
	var got scanResponse
	ts.do("GET", "/v1/scans/"+sc.ID.String(), tok, nil, &got)
	if got.CallbackURL != hook {
		t.Errorf("GET callback_url = %q, want %q", got.CallbackURL, hook)
	}
}

func TestCallbackURLIsPartOfIdempotentRequest(t *testing.T) {
	ts := newTestServer(t)
	ts.srv.Callbacks = CallbackPolicy{Enabled: true}
	ts.h = ts.srv.Handler()
	tok := ts.signup("dana@example.com")

	send := func(url string) int {
		body := `{"kind": "toolsentry", "input": {"document": []}, "callback_url": "` + url + `"}`
		r := httptest.NewRequest(http.MethodPost, "/v1/scans", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set(idempotencyHeader, "retry-1")
		rec := httptest.NewRecorder()
		ts.h.ServeHTTP(rec, r)
		return rec.Code
	}
	if c := send("https://a.example.com/"); c != http.StatusAccepted {
		t.Fatalf("first: %d", c)
	}
	if c := send("https://a.example.com/"); c != http.StatusOK {
		t.Errorf("replay: %d, want 200", c)
	}
	if c := send("https://b.example.com/"); c != http.StatusUnprocessableEntity {
		t.Errorf("same key, other callback: %d, want 422", c)
	}
}

func TestDeleteScan(t *testing.T) {
	ts := newTestServer(t)
	dana := ts.signup("dana@example.com")
	eve := ts.signup("eve@example.com")
	var sc scanResponse
	ts.do("POST", "/v1/scans", dana, toolsentryScan, &sc)
	path := "/v1/scans/" + sc.ID.String()

	steps := []struct {
		name, method, path, token string
		want                      int
	}{
		{"no token", "DELETE", path, "", http.StatusUnauthorized},
		{"still queued", "DELETE", path, dana, http.StatusConflict},
		{"cancel", "POST", path + "/cancel", dana, http.StatusOK},
		{"another user", "DELETE", path, eve, http.StatusNotFound},
		{"owner", "DELETE", path, dana, http.StatusNoContent},
		{"read it back", "GET", path, dana, http.StatusNotFound},
		{"delete it twice", "DELETE", path, dana, http.StatusNotFound},
		{"malformed id", "DELETE", "/v1/scans/not-a-uuid", dana, http.StatusNotFound},
	}
	for _, st := range steps {
		if c := ts.do(st.method, st.path, st.token, nil, nil); c != st.want {
			t.Errorf("%s: status %d, want %d", st.name, c, st.want)
		}
	}
}

func TestRedeliverCallback(t *testing.T) {
	ts := newTestServer(t)
	ts.srv.Callbacks = CallbackPolicy{Enabled: true}
	ts.h = ts.srv.Handler()
	dana := ts.signup("dana@example.com")
	eve := ts.signup("eve@example.com")
	ctx := context.Background()

	submit := func(body any) scanResponse {
		var sc scanResponse
		if c := ts.do("POST", "/v1/scans", dana, body, &sc); c != http.StatusAccepted {
			t.Fatalf("submit: status %d", c)
		}
		return sc
	}
	finish := func(sc scanResponse) {
		if _, err := ts.store.ClaimScan(ctx, sc.ID); err != nil {
			t.Fatal(err)
		}
		if err := ts.store.CompleteScan(ctx, sc.ID, json.RawMessage(`{}`)); err != nil {
			t.Fatal(err)
		}
	}
	redeliver := func(sc scanResponse, token string) int {
		return ts.do("POST", "/v1/scans/"+sc.ID.String()+"/redeliver", token, nil, nil)
	}

	plain := submit(toolsentryScan)
	finish(plain)
	if c := redeliver(plain, dana); c != http.StatusConflict {
		t.Errorf("scan without a callback: %d, want 409", c)
	}

	sc := submit(`{"kind": "toolsentry", "input": {"document": []}, "callback_url": "https://hooks.example.com/"}`)
	if c := redeliver(sc, dana); c != http.StatusConflict {
		t.Errorf("queued scan: %d, want 409", c)
	}
	finish(sc)
	if err := ts.store.FinishCallback(ctx, sc.ID); err != nil {
		t.Fatal(err)
	}
	if c := redeliver(sc, eve); c != http.StatusNotFound {
		t.Errorf("another user: %d, want 404", c)
	}
	if c := redeliver(sc, dana); c != http.StatusAccepted {
		t.Errorf("owner: %d, want 202", c)
	}
	due, err := ts.store.ClaimCallbacks(ctx, time.Minute, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 || due[0].ScanID != sc.ID {
		t.Errorf("due callbacks = %+v, want the one of %s", due, sc.ID)
	}

	ts.srv.Callbacks = CallbackPolicy{}
	if c := redeliver(sc, dana); c != http.StatusConflict {
		t.Errorf("callbacks off: %d, want 409", c)
	}
	if c := redeliver(sc, eve); c != http.StatusNotFound {
		t.Errorf("callbacks off, another user: %d, want 404", c)
	}
}

func TestRedeliverCallbackIsRateLimited(t *testing.T) {
	ts := newTestServer(t)
	ts.srv.Limiter = &countingLimiter{n: 1}
	ts.h = ts.srv.Handler()
	tok := ts.signup("dana@example.com")
	path := "/v1/scans/" + uuid.NewString() + "/redeliver"
	if c := ts.do("POST", path, tok, nil, nil); c != http.StatusNotFound {
		t.Errorf("first request: %d, want 404", c)
	}
	if c := ts.do("POST", path, tok, nil, nil); c != http.StatusTooManyRequests {
		t.Errorf("second request: %d, want 429", c)
	}
}
