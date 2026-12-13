package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	apispec "github.com/roei10101/scanhub/api"
)

// TestSpecMatchesRoutes fails when the OpenAPI document lists an
// operation the router does not serve, so the docs cannot drift from
// the code unnoticed.
func TestSpecMatchesRoutes(t *testing.T) {
	var spec struct {
		Paths map[string]map[string]any `yaml:"paths"`
	}
	if err := yaml.Unmarshal(apispec.OpenAPI, &spec); err != nil {
		t.Fatalf("parse openapi.yaml: %v", err)
	}
	if len(spec.Paths) == 0 {
		t.Fatal("spec has no paths")
	}

	h := (&Server{Log: discard}).Handler()
	for path, item := range spec.Paths {
		for method := range item {
			if method == "parameters" {
				continue
			}
			url := strings.ReplaceAll(path, "{id}", "00000000-0000-0000-0000-000000000000")
			r := httptest.NewRequest(strings.ToUpper(method), url, nil)
			rec := httptest.NewRecorder()
			func() {
				// Handlers may touch nil dependencies here; only routing
				// matters for this test.
				defer func() { _ = recover() }()
				h.ServeHTTP(rec, r)
			}()
			// The mux answers unknown routes with text/plain 404 or 405;
			// our handlers always answer with JSON.
			if rec.Code == http.StatusMethodNotAllowed ||
				(rec.Code == http.StatusNotFound && strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain")) {
				t.Errorf("%s %s is in the spec but not routed (status %d)", strings.ToUpper(method), path, rec.Code)
			}
		}
	}
}

func TestServesSpec(t *testing.T) {
	rec := httptest.NewRecorder()
	(&Server{Log: discard}).Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/openapi.yaml", nil))
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), "openapi: 3.1") {
		t.Errorf("status %d, body starts %.20q", rec.Code, rec.Body.String())
	}
}
