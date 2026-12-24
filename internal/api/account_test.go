package api

import (
	"context"
	"net/http"
	"slices"
	"testing"
)

func TestDeleteAccount(t *testing.T) {
	ts := newTestServer(t)
	tok := ts.login("omer@example.com")

	var sc scanResponse
	if c := ts.do("POST", "/v1/scans", tok.AccessToken, toolsentryScan, &sc); c != http.StatusAccepted {
		t.Fatalf("create scan: status %d", c)
	}
	if _, err := ts.store.ClaimScan(context.Background(), sc.ID); err != nil {
		t.Fatal(err)
	}

	body := map[string]string{"password": oldPassword}
	if c := ts.do("POST", "/v1/auth/delete-account", tok.AccessToken, body, nil); c != http.StatusNoContent {
		t.Fatalf("delete: status %d, want 204", c)
	}
	if !slices.Equal(ts.queue.canceled, []string{sc.ID.String()}) {
		t.Errorf("published cancels %v, want [%s]", ts.queue.canceled, sc.ID)
	}

	creds := map[string]string{"email": "omer@example.com", "password": oldPassword}
	if c := ts.do("POST", "/v1/auth/login", "", creds, nil); c != http.StatusUnauthorized {
		t.Errorf("login: status %d, want 401", c)
	}
	if c := ts.do("POST", "/v1/auth/refresh", "", map[string]string{"refresh_token": tok.RefreshToken}, nil); c != http.StatusUnauthorized {
		t.Errorf("refresh: status %d, want 401", c)
	}
	// The access token still verifies, but there is nothing behind it.
	if c := ts.do("GET", "/v1/scans/"+sc.ID.String(), tok.AccessToken, nil, nil); c != http.StatusNotFound {
		t.Errorf("get scan: status %d, want 404", c)
	}
	if c := ts.do("POST", "/v1/scans", tok.AccessToken, toolsentryScan, nil); c != http.StatusUnauthorized {
		t.Errorf("create scan: status %d, want 401", c)
	}
	if c := ts.do("POST", "/v1/auth/delete-account", tok.AccessToken, body, nil); c != http.StatusForbidden {
		t.Errorf("second delete: status %d, want 403", c)
	}

	// The email is free again, and the new account starts empty.
	var list struct {
		Scans []scanResponse `json:"scans"`
	}
	if c := ts.do("GET", "/v1/scans", ts.signup("omer@example.com"), nil, &list); c != http.StatusOK || len(list.Scans) != 0 {
		t.Errorf("new account: status %d, scans %v", c, list.Scans)
	}
}

func TestDeleteAccountRefusals(t *testing.T) {
	ts := newTestServer(t)
	tok := ts.login("omer@example.com")

	for name, tc := range map[string]struct {
		token string
		body  any
		want  int
	}{
		"no token":       {"", map[string]string{"password": oldPassword}, http.StatusUnauthorized},
		"wrong password": {tok.AccessToken, map[string]string{"password": "not the password"}, http.StatusForbidden},
		"no password":    {tok.AccessToken, map[string]string{}, http.StatusForbidden},
		"no body":        {tok.AccessToken, nil, http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			if c := ts.do("POST", "/v1/auth/delete-account", tc.token, tc.body, nil); c != tc.want {
				t.Errorf("status %d, want %d", c, tc.want)
			}
		})
	}
	if c := ts.do("GET", "/v1/scans", tok.AccessToken, nil, nil); c != http.StatusOK {
		t.Errorf("list after refused deletes: status %d, want 200", c)
	}
	if c := ts.do("POST", "/v1/auth/refresh", "", map[string]string{"refresh_token": tok.RefreshToken}, nil); c != http.StatusOK {
		t.Errorf("refresh after refused deletes: status %d, want 200", c)
	}
}
