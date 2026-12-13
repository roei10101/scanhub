package api

import (
	"context"
	"errors"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/roei10101/scanhub/internal/auth"
	"github.com/roei10101/scanhub/internal/store"
)

const (
	authBodyLimit = 4 << 10
	maxEmailLen   = 254
)

type credentials struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type userResponse struct {
	ID        uuid.UUID `json:"id"`
	Email     string    `json:"email"`
	CreatedAt time.Time `json:"created_at"`
}

type tokenResponse struct {
	AccessToken string    `json:"access_token"`
	TokenType   string    `json:"token_type"`
	ExpiresAt   time.Time `json:"expires_at"`
}

func validEmail(s string) bool {
	if len(s) > maxEmailLen {
		return false
	}
	// ParseAddress accepts display names ("Dana <d@x>"); require the
	// result to be exactly the input so only bare addresses pass.
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	var c credentials
	if err := decodeJSON(w, r, authBodyLimit, &c); err != nil {
		badRequest(w, err)
		return
	}
	c.Email = strings.TrimSpace(c.Email)
	if !validEmail(c.Email) {
		writeError(w, http.StatusBadRequest, "email is not a valid address")
		return
	}
	hash, err := auth.HashPassword(c.Password)
	if errors.Is(err, auth.ErrWeakPassword) {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	u, err := s.Store.CreateUser(r.Context(), c.Email, hash)
	if errors.Is(err, store.ErrEmailTaken) {
		writeError(w, http.StatusConflict, "an account with this email already exists")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, userResponse{ID: u.ID, Email: u.Email, CreatedAt: u.CreatedAt})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var c credentials
	if err := decodeJSON(w, r, authBodyLimit, &c); err != nil {
		badRequest(w, err)
		return
	}
	u, err := s.Store.UserByEmail(r.Context(), strings.TrimSpace(c.Email))
	switch {
	case errors.Is(err, store.ErrNotFound):
		err = auth.CheckPasswordAgainstNothing(c.Password)
	case err == nil:
		err = auth.CheckPassword(u.PasswordHash, c.Password)
	}
	if errors.Is(err, auth.ErrBadCredentials) {
		writeError(w, http.StatusUnauthorized, "invalid email or password")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	token, exp, err := s.Tokens.Issue(u.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, tokenResponse{AccessToken: token, TokenType: "Bearer", ExpiresAt: exp})
}

// requireAuth rejects requests without a valid bearer token and puts
// the caller's user ID in the request context.
func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="scanhub"`)
			writeError(w, http.StatusUnauthorized, "missing bearer token")
			return
		}
		id, err := s.Tokens.Verify(token)
		if err != nil {
			w.Header().Set("WWW-Authenticate", `Bearer realm="scanhub", error="invalid_token"`)
			writeError(w, http.StatusUnauthorized, err.Error())
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), userIDKey, id)))
	}
}

func userIDFrom(ctx context.Context) uuid.UUID {
	id, _ := ctx.Value(userIDKey).(uuid.UUID)
	return id
}

// internalError logs the real error and returns a generic 500, so
// database messages never reach the client.
func (s *Server) internalError(w http.ResponseWriter, r *http.Request, err error) {
	s.Log.Error("internal error", "request_id", requestIDFrom(r.Context()), "err", err)
	writeError(w, http.StatusInternalServerError, "")
}
