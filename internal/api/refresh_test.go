package api

import (
	"net/http"
	"testing"
)

func (ts *testServer) login(email string) tokenResponse {
	ts.t.Helper()
	ts.signup(email)
	var tok tokenResponse
	creds := map[string]string{"email": email, "password": "correct horse battery"}
	if c := ts.do("POST", "/v1/auth/login", "", creds, &tok); c != http.StatusOK {
		ts.t.Fatalf("login: status %d", c)
	}
	if tok.RefreshToken == "" || tok.RefreshExpiresAt == nil {
		ts.t.Fatalf("login returned no refresh token: %+v", tok)
	}
	return tok
}

func TestRefreshRotatesTheToken(t *testing.T) {
	ts := newTestServer(t)
	first := ts.login("dana@example.com")

	var next tokenResponse
	if c := ts.do("POST", "/v1/auth/refresh", "", map[string]string{"refresh_token": first.RefreshToken}, &next); c != http.StatusOK {
		t.Fatalf("refresh: status %d", c)
	}
	if next.AccessToken == "" || next.RefreshToken == "" || next.RefreshToken == first.RefreshToken {
		t.Fatalf("refresh did not issue a new pair: %+v", next)
	}
	if c := ts.do("GET", "/v1/scans", next.AccessToken, nil, nil); c != http.StatusOK {
		t.Errorf("new access token rejected: status %d", c)
	}
}

func TestRefreshReuseRevokesTheLogin(t *testing.T) {
	ts := newTestServer(t)
	first := ts.login("dana@example.com")

	var next tokenResponse
	if c := ts.do("POST", "/v1/auth/refresh", "", map[string]string{"refresh_token": first.RefreshToken}, &next); c != http.StatusOK {
		t.Fatalf("refresh: status %d", c)
	}
	var p problem
	if c := ts.do("POST", "/v1/auth/refresh", "", map[string]string{"refresh_token": first.RefreshToken}, &p); c != http.StatusUnauthorized {
		t.Fatalf("reused token: status %d, want 401", c)
	}
	if p.Detail != "invalid or expired refresh token" {
		t.Errorf("detail %q", p.Detail)
	}
	if c := ts.do("POST", "/v1/auth/refresh", "", map[string]string{"refresh_token": next.RefreshToken}, nil); c != http.StatusUnauthorized {
		t.Errorf("successor still works after reuse: status %d", c)
	}
}

func TestLogoutRevokesRefreshToken(t *testing.T) {
	ts := newTestServer(t)
	tok := ts.login("dana@example.com")
	body := map[string]string{"refresh_token": tok.RefreshToken}

	if c := ts.do("POST", "/v1/auth/logout", "", body, nil); c != http.StatusNoContent {
		t.Fatalf("logout: status %d", c)
	}
	if c := ts.do("POST", "/v1/auth/refresh", "", body, nil); c != http.StatusUnauthorized {
		t.Errorf("refresh after logout: status %d, want 401", c)
	}
	if c := ts.do("POST", "/v1/auth/logout", "", body, nil); c != http.StatusNoContent {
		t.Errorf("second logout: status %d, want 204", c)
	}
}

func TestRefreshRejectsBadInput(t *testing.T) {
	ts := newTestServer(t)
	for name, body := range map[string]any{
		"empty":   map[string]string{},
		"unknown": map[string]string{"refresh_token": "not-a-token"},
		"garbage": "{",
	} {
		t.Run(name, func(t *testing.T) {
			c := ts.do("POST", "/v1/auth/refresh", "", body, nil)
			if c != http.StatusBadRequest && c != http.StatusUnauthorized {
				t.Errorf("status %d, want 400 or 401", c)
			}
		})
	}
}

func TestRefreshTokensCanBeTurnedOff(t *testing.T) {
	ts := newTestServer(t)
	ts.srv.RefreshTTL = 0
	ts.h = ts.srv.Handler()
	ts.signup("dana@example.com")

	var tok tokenResponse
	creds := map[string]string{"email": "dana@example.com", "password": "correct horse battery"}
	if c := ts.do("POST", "/v1/auth/login", "", creds, &tok); c != http.StatusOK || tok.RefreshToken != "" {
		t.Fatalf("status %d, refresh token %q; want none", c, tok.RefreshToken)
	}
	if c := ts.do("POST", "/v1/auth/refresh", "", map[string]string{"refresh_token": "x"}, nil); c != http.StatusNotFound {
		t.Errorf("refresh with refresh tokens off: status %d, want 404", c)
	}
}
