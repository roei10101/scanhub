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

func TestAPIKeyReachesScansOnly(t *testing.T) {
	ts := newTestServer(t)
	tok := ts.signup("omer@example.com")
	key := ts.newAPIKey(tok, "ci")

	var sc scanResponse
	if c := ts.do("POST", "/v1/scans", key.Key, toolsentryScan, &sc); c != http.StatusAccepted {
		t.Fatalf("create scan with a key: status %d", c)
	}
	path := "/v1/scans/" + sc.ID.String()
	// The key acts as its owner, in both directions.
	for name, bearer := range map[string]string{"key": key.Key, "access token": tok} {
		if c := ts.do("GET", path, bearer, nil, nil); c != http.StatusOK {
			t.Errorf("get scan with the %s: status %d, want 200", name, c)
		}
	}
	noa := ts.newAPIKey(ts.signup("noa@example.com"), "ci")
	if c := ts.do("GET", path, noa.Key, nil, nil); c != http.StatusNotFound {
		t.Errorf("get scan with another user's key: status %d, want 404", c)
	}

	password := map[string]string{"password": oldPassword}
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/v1/api-keys", nil},
		{"POST", "/v1/api-keys", map[string]string{"name": "second", "password": oldPassword}},
		{"DELETE", "/v1/api-keys/" + key.ID.String(), nil},
		{"POST", "/v1/auth/password", map[string]string{"current_password": oldPassword, "new_password": newPassword}},
		{"POST", "/v1/auth/delete-account", password},
	} {
		if c := ts.do(tc.method, tc.path, key.Key, tc.body, nil); c != http.StatusForbidden {
			t.Errorf("%s %s with a key: status %d, want 403", tc.method, tc.path, c)
		}
	}
}

func TestAPIKeyStopsWorking(t *testing.T) {
	ts := newTestServer(t)
	tok := ts.signup("omer@example.com")
	key := ts.newAPIKey(tok, "ci")

	if c := ts.do("GET", "/v1/scans", key.Key+"x", nil, nil); c != http.StatusUnauthorized {
		t.Errorf("unknown key: status %d, want 401", c)
	}
	// A password change ends logins, not keys: a CI job should not break
	// because its owner rotated a password.
	body := map[string]string{"current_password": oldPassword, "new_password": newPassword}
	if c := ts.do("POST", "/v1/auth/password", tok, body, nil); c != http.StatusOK {
		t.Fatalf("change password: status %d", c)
	}
	if c := ts.do("GET", "/v1/scans", key.Key, nil, nil); c != http.StatusOK {
		t.Errorf("after a password change: status %d, want 200", c)
	}
	if c := ts.do("DELETE", "/v1/api-keys/"+key.ID.String(), tok, nil, nil); c != http.StatusNoContent {
		t.Fatalf("delete: status %d", c)
	}
	if c := ts.do("GET", "/v1/scans", key.Key, nil, nil); c != http.StatusUnauthorized {
		t.Errorf("deleted key: status %d, want 401", c)
	}
}
