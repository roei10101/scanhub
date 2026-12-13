package api

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/roei10101/scanhub/internal/store"
)

const toolsentryScan = `{"kind": "toolsentry", "input": {"document": [{"name": "add", "description": "Adds numbers"}]}}`

func TestScansRequireAuth(t *testing.T) {
	ts := newTestServer(t)
	for _, tok := range []string{"", "not-a-token"} {
		if c := ts.do("POST", "/v1/scans", tok, toolsentryScan, nil); c != http.StatusUnauthorized {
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
}
