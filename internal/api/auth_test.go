package api

import (
	"net/http"
	"testing"
)

func TestRegister(t *testing.T) {
	ts := newTestServer(t)
	var u userResponse
	code := ts.do("POST", "/v1/auth/register", "", map[string]string{
		"email": "dana@example.com", "password": "correct horse battery",
	}, &u)
	if code != http.StatusCreated || u.Email != "dana@example.com" {
		t.Fatalf("status %d, user %+v", code, u)
	}

	cases := []struct {
		name string
		body any
		want int
	}{
		{"duplicate", map[string]string{"email": "DANA@example.com", "password": "correct horse battery"}, http.StatusConflict},
		{"bad email", map[string]string{"email": "Dana <dana@example.com>", "password": "correct horse battery"}, http.StatusBadRequest},
		{"short password", map[string]string{"email": "eve@example.com", "password": "short"}, http.StatusBadRequest},
		{"unknown field", map[string]any{"email": "eve@example.com", "password": "correct horse battery", "admin": true}, http.StatusBadRequest},
		{"not json", "email=eve", http.StatusBadRequest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ts.do("POST", "/v1/auth/register", "", c.body, nil); got != c.want {
				t.Errorf("status %d, want %d", got, c.want)
			}
		})
	}
}

func TestLogin(t *testing.T) {
	ts := newTestServer(t)
	ts.signup("dana@example.com")

	var tok tokenResponse
	code := ts.do("POST", "/v1/auth/login", "", map[string]string{
		"email": "Dana@Example.com", "password": "correct horse battery",
	}, &tok)
	if code != http.StatusOK || tok.AccessToken == "" || tok.TokenType != "Bearer" {
		t.Fatalf("status %d, token %+v", code, tok)
	}

	for name, creds := range map[string]map[string]string{
		"wrong password": {"email": "dana@example.com", "password": "wrong horse battery"},
		"unknown email":  {"email": "nobody@example.com", "password": "correct horse battery"},
	} {
		t.Run(name, func(t *testing.T) {
			var p problem
			if c := ts.do("POST", "/v1/auth/login", "", creds, &p); c != http.StatusUnauthorized {
				t.Errorf("status %d, want 401", c)
			}
			// Same message either way, so the endpoint does not reveal
			// which emails are registered.
			if p.Detail != "invalid email or password" {
				t.Errorf("detail %q", p.Detail)
			}
		})
	}
}
