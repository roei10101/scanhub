package api

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/roei10101/scanhub/internal/metrics"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestRequestID(t *testing.T) {
	var seen string
	h := requestID(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		seen = requestIDFrom(r.Context())
	}))

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Request-ID", "abc-123")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if seen != "abc-123" || rec.Header().Get("X-Request-ID") != "abc-123" {
		t.Errorf("caller's id not kept: ctx=%q header=%q", seen, rec.Header().Get("X-Request-ID"))
	}

	r = httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Request-ID", "bad id\nwith newline")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if seen == "" || seen == r.Header.Get("X-Request-ID") {
		t.Errorf("malformed id was not replaced: %q", seen)
	}
}

func TestRecoverPanics(t *testing.T) {
	h := recoverPanics(discard, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status %d, want 500", rec.Code)
	}
}

func TestRequestMetricsUseTheRoutePattern(t *testing.T) {
	m := metrics.New()
	s := &Server{Log: discard, Metrics: m}
	h := s.Handler()
	for _, path := range []string{"/healthz", "/healthz", "/no/such/path", "/v1/scans/1234"} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, nil))
	}

	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	out := rec.Body.String()
	for _, want := range []string{
		`scanhub_http_request_duration_seconds_count{code="200",route="GET /healthz"} 2`,
		`scanhub_http_request_duration_seconds_count{code="404",route="unmatched"} 1`,
		// The ID stays out of the label: one series per route, not per scan.
		`scanhub_http_request_duration_seconds_count{code="401",route="GET /v1/scans/{id}"} 1`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("metrics are missing %q", want)
		}
	}
}
