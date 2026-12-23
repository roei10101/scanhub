package api

import (
	"net/http"
	"strings"
	"testing"
)

const (
	oldPassword = "correct horse battery" // what signup uses
	newPassword = "staple battery horse"
)

func TestChangePassword(t *testing.T) {
	ts := newTestServer(t)
	before := ts.login("omer@example.com")

	var after tokenResponse
	body := map[string]string{"current_password": oldPassword, "new_password": newPassword}
	if c := ts.do("POST", "/v1/auth/password", before.AccessToken, body, &after); c != http.StatusOK {
		t.Fatalf("change: status %d", c)
	}

	if c := ts.do("POST", "/v1/auth/refresh", "", map[string]string{"refresh_token": before.RefreshToken}, nil); c != http.StatusUnauthorized {
		t.Errorf("old refresh token: status %d, want 401", c)
	}
	if c := ts.do("POST", "/v1/auth/refresh", "", map[string]string{"refresh_token": after.RefreshToken}, nil); c != http.StatusOK {
		t.Errorf("new refresh token: status %d, want 200", c)
	}
	for password, want := range map[string]int{oldPassword: http.StatusUnauthorized, newPassword: http.StatusOK} {
		creds := map[string]string{"email": "omer@example.com", "password": password}
		if c := ts.do("POST", "/v1/auth/login", "", creds, nil); c != want {
			t.Errorf("login with %q: status %d, want %d", password, c, want)
		}
	}
}

func TestChangePasswordRefusals(t *testing.T) {
	ts := newTestServer(t)
	tok := ts.login("omer@example.com")

	for name, tc := range map[string]struct {
		token, current, next string
		want                 int
	}{
		"no token":       {"", oldPassword, newPassword, http.StatusUnauthorized},
		"wrong current":  {tok.AccessToken, "not the password", newPassword, http.StatusForbidden},
		"new too short":  {tok.AccessToken, oldPassword, "short", http.StatusBadRequest},
		"new too long":   {tok.AccessToken, oldPassword, strings.Repeat("x", 73), http.StatusBadRequest},
		"same as before": {tok.AccessToken, oldPassword, oldPassword, http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			body := map[string]string{"current_password": tc.current, "new_password": tc.next}
			if c := ts.do("POST", "/v1/auth/password", tc.token, body, nil); c != tc.want {
				t.Errorf("status %d, want %d", c, tc.want)
			}
		})
	}

	// None of the refused requests may have ended the login.
	if c := ts.do("POST", "/v1/auth/refresh", "", map[string]string{"refresh_token": tok.RefreshToken}, nil); c != http.StatusOK {
		t.Errorf("refresh after refused changes: status %d, want 200", c)
	}
}
