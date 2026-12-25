package api

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

type apiKeyList struct {
	Keys []apiKeyResponse `json:"api_keys"`
}

// newAPIKey creates a key for the account behind an access token.
func (ts *testServer) newAPIKey(token, name string) apiKeyResponse {
	ts.t.Helper()
	var key apiKeyResponse
	body := map[string]string{"name": name, "password": oldPassword}
	if c := ts.do("POST", "/v1/api-keys", token, body, &key); c != http.StatusCreated {
		ts.t.Fatalf("create API key: status %d", c)
	}
	return key
}

func TestManageAPIKeys(t *testing.T) {
	ts := newTestServer(t)
	omer, noa := ts.signup("omer@example.com"), ts.signup("noa@example.com")

	key := ts.newAPIKey(omer, " nightly CI ")
	if key.Name != "nightly CI" || !strings.HasPrefix(key.Key, key.Hint) {
		t.Errorf("created key = %+v", key)
	}

	var list apiKeyList
	if c := ts.do("GET", "/v1/api-keys", omer, nil, &list); c != http.StatusOK || len(list.Keys) != 1 {
		t.Fatalf("list: status %d, %+v", c, list)
	}
	if got := list.Keys[0]; got.ID != key.ID || got.Key != "" {
		t.Errorf("listed key = %+v, want %s without its secret", got, key.ID)
	}

	path := "/v1/api-keys/" + key.ID.String()
	if c := ts.do("DELETE", path, noa, nil, nil); c != http.StatusNotFound {
		t.Errorf("delete by another user: status %d, want 404", c)
	}
	if c := ts.do("DELETE", path, omer, nil, nil); c != http.StatusNoContent {
		t.Errorf("delete: status %d, want 204", c)
	}
	if c := ts.do("DELETE", path, omer, nil, nil); c != http.StatusNotFound {
		t.Errorf("second delete: status %d, want 404", c)
	}
	if c := ts.do("DELETE", "/v1/api-keys/nope", omer, nil, nil); c != http.StatusNotFound {
		t.Errorf("malformed ID: status %d, want 404", c)
	}
}

func TestCreateAPIKeyRefusals(t *testing.T) {
	ts := newTestServer(t)
	tok := ts.signup("omer@example.com")

	for name, tc := range map[string]struct {
		token string
		body  map[string]any
		want  int
	}{
		"no token":        {"", map[string]any{"name": "ci", "password": oldPassword}, http.StatusUnauthorized},
		"wrong password":  {tok, map[string]any{"name": "ci", "password": "not the password"}, http.StatusForbidden},
		"no password":     {tok, map[string]any{"name": "ci"}, http.StatusForbidden},
		"no name":         {tok, map[string]any{"password": oldPassword}, http.StatusBadRequest},
		"blank name":      {tok, map[string]any{"name": "  ", "password": oldPassword}, http.StatusBadRequest},
		"long name":       {tok, map[string]any{"name": strings.Repeat("x", 65), "password": oldPassword}, http.StatusBadRequest},
		"control in name": {tok, map[string]any{"name": "a\x1b[2J", "password": oldPassword}, http.StatusBadRequest},
		"already expired": {tok, map[string]any{"name": "ci", "password": oldPassword, "expires_at": time.Now().Add(-time.Hour)}, http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			if c := ts.do("POST", "/v1/api-keys", tc.token, tc.body, nil); c != tc.want {
				t.Errorf("status %d, want %d", c, tc.want)
			}
		})
	}
	var list apiKeyList
	if c := ts.do("GET", "/v1/api-keys", tok, nil, &list); c != http.StatusOK || list.Keys == nil || len(list.Keys) != 0 {
		t.Errorf("after refusals: status %d, keys %v, want []", c, list.Keys)
	}
}
