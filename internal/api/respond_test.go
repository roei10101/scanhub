package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDecodeJSON(t *testing.T) {
	type body struct {
		Name string `json:"name"`
	}
	cases := []struct {
		in      string
		wantErr string
	}{
		{`{"name": "dana"}`, ""},
		{``, "empty"},
		{`{"name": "dana", "admin": true}`, "unknown field"},
		{`{"name": "dana"} {"name": "eve"}`, "single JSON object"},
		{`{"name": "` + strings.Repeat("a", 200) + `"}`, "larger than"},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(c.in))
		var b body
		err := decodeJSON(httptest.NewRecorder(), r, 100, &b)
		if c.wantErr == "" {
			if err != nil {
				t.Errorf("%q: %v", c.in, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.wantErr) {
			t.Errorf("%q: got %v, want an error containing %q", c.in, err, c.wantErr)
		}
	}
}

func TestWriteErrorUsesProblemDetails(t *testing.T) {
	rec := httptest.NewRecorder()
	writeError(rec, http.StatusNotFound, "scan not found")

	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Errorf("content type %q", ct)
	}
	var p problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.Status != 404 || p.Title != "Not Found" || p.Detail != "scan not found" {
		t.Errorf("problem = %+v", p)
	}
}
