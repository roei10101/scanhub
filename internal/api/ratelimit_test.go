package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/roei10101/scanhub/internal/ratelimit"
)

// countingLimiter allows the first n calls per name and key.
type countingLimiter struct {
	n    int64
	seen map[string]int64
	err  error
}

func (l *countingLimiter) Allow(_ context.Context, name, key string, _ ratelimit.Rule) (ratelimit.Result, error) {
	if l.err != nil {
		return ratelimit.Result{}, l.err
	}
	if l.seen == nil {
		l.seen = map[string]int64{}
	}
	l.seen[name+"/"+key]++
	if l.seen[name+"/"+key] > l.n {
		return ratelimit.Result{RetryAfter: 1500 * time.Millisecond}, nil
	}
	return ratelimit.Result{Allowed: true}, nil
}

func okHandler(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }

func TestLimitRefusesOverBudget(t *testing.T) {
	s := &Server{Limiter: &countingLimiter{n: 1}, Log: discard}
	h := s.limit("login", ratelimit.Rule{}, s.clientIP, okHandler)

	req := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.RemoteAddr = "198.51.100.4:5555"
		rec := httptest.NewRecorder()
		h(rec, r)
		return rec
	}
	if c := req().Code; c != http.StatusNoContent {
		t.Fatalf("first request: status %d", c)
	}
	rec := req()
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second request: status %d, want 429", rec.Code)
	}
	if got := rec.Header().Get("Retry-After"); got != "2" {
		t.Errorf("Retry-After = %q, want 2 (rounded up)", got)
	}
}

func TestLimitFailsOpen(t *testing.T) {
	s := &Server{Limiter: &countingLimiter{err: errors.New("redis down")}, Log: discard}
	rec := httptest.NewRecorder()
	s.limit("login", ratelimit.Rule{}, s.clientIP, okHandler)(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	if rec.Code != http.StatusNoContent {
		t.Errorf("status %d, want the request to pass when the limiter fails", rec.Code)
	}
}

func TestClientIP(t *testing.T) {
	cases := []struct {
		name, header, value, remote, want string
	}{
		{"peer address", "", "", "192.0.2.1:4000", "192.0.2.1"},
		{"header ignored when not configured", "", "203.0.113.9", "192.0.2.1:4000", "192.0.2.1"},
		{"trusted header", "X-Real-IP", "203.0.113.9", "10.0.0.2:4000", "203.0.113.9"},
		{"left-most of a list", "X-Forwarded-For", "203.0.113.9, 10.0.0.1", "10.0.0.2:4000", "203.0.113.9"},
		{"ipv6", "X-Real-IP", "2001:db8::1", "10.0.0.2:4000", "2001:db8::1"},
		{"garbage falls back to peer", "X-Real-IP", "not-an-ip", "10.0.0.2:4000", "10.0.0.2"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := &Server{ClientIPHeader: c.header}
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = c.remote
			if c.value != "" {
				r.Header.Set("X-Real-IP", c.value)
				r.Header.Set("X-Forwarded-For", c.value)
			}
			if got := s.clientIP(r); got != c.want {
				t.Errorf("clientIP = %q, want %q", got, c.want)
			}
		})
	}
}
