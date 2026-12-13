package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHealthAndReadiness(t *testing.T) {
	ready := error(nil)
	s := &Server{Log: discard, Ready: func(context.Context) error { return ready }}
	h := s.Handler()

	get := func(path string) int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Code
	}
	if c := get("/healthz"); c != http.StatusOK {
		t.Errorf("healthz = %d", c)
	}
	if c := get("/readyz"); c != http.StatusOK {
		t.Errorf("readyz = %d", c)
	}
	ready = errors.New("redis down")
	if c := get("/readyz"); c != http.StatusServiceUnavailable {
		t.Errorf("readyz with a dependency down = %d, want 503", c)
	}
	if c := get("/healthz"); c != http.StatusOK {
		t.Errorf("healthz must not depend on dependencies, got %d", c)
	}
}
