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
	AccessToken      string     `json:"access_token"`
	TokenType        string     `json:"token_type"`
	ExpiresAt        time.Time  `json:"expires_at"`
	RefreshToken     string     `json:"refresh_token,omitempty"`
	RefreshExpiresAt *time.Time `json:"refresh_expires_at,omitempty"`
}

type passwordChange struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

type accountDeletion struct {
	Password string `json:"password"`
}

type refreshRequest struct {
	RefreshToken string `json:"refresh_token"`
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
	resp, err := s.issueTokens(r.Context(), u.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// issueTokens returns an access token and, when refresh tokens are on,
// the first refresh token of a new family.
func (s *Server) issueTokens(ctx context.Context, userID uuid.UUID) (tokenResponse, error) {
	access, exp, err := s.Tokens.Issue(userID)
	if err != nil {
		return tokenResponse{}, err
	}
	resp := tokenResponse{AccessToken: access, TokenType: "Bearer", ExpiresAt: exp}
	if s.RefreshTTL <= 0 {
		return resp, nil
	}
	refresh, hash := auth.NewRefreshToken()
	refreshExp := time.Now().Add(s.RefreshTTL).UTC()
	if err := s.Store.CreateRefreshToken(ctx, userID, uuid.New(), hash, refreshExp); err != nil {
		return tokenResponse{}, err
	}
	resp.RefreshToken, resp.RefreshExpiresAt = refresh, &refreshExp
	return resp, nil
}

// refresh exchanges a refresh token for a new access token and a new
// refresh token. The presented token stops working.
func (s *Server) refresh(w http.ResponseWriter, r *http.Request) {
	if s.RefreshTTL <= 0 {
		writeError(w, http.StatusNotFound, "")
		return
	}
	var req refreshRequest
	if err := decodeJSON(w, r, authBodyLimit, &req); err != nil {
		badRequest(w, err)
		return
	}
	if req.RefreshToken == "" {
		writeError(w, http.StatusBadRequest, "refresh_token is required")
		return
	}
	next, nextHash := auth.NewRefreshToken()
	nextExp := time.Now().Add(s.RefreshTTL).UTC()
	userID, err := s.Store.RotateRefreshToken(r.Context(), auth.HashRefreshToken(req.RefreshToken), nextHash, nextExp)
	if errors.Is(err, store.ErrRefreshReused) {
		s.Log.Warn("refresh token reuse; token family revoked", "request_id", requestIDFrom(r.Context()))
	}
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrRefreshReused) {
		// One message for unknown, expired, revoked and reused tokens.
		writeError(w, http.StatusUnauthorized, "invalid or expired refresh token")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	access, exp, err := s.Tokens.Issue(userID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, tokenResponse{
		AccessToken: access, TokenType: "Bearer", ExpiresAt: exp,
		RefreshToken: next, RefreshExpiresAt: &nextExp,
	})
}

// logout revokes a refresh token and every token rotated from the same
// login. Access tokens already issued stay valid until they expire.
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	var req refreshRequest
	if err := decodeJSON(w, r, authBodyLimit, &req); err != nil {
		badRequest(w, err)
		return
	}
	if req.RefreshToken == "" {
		writeError(w, http.StatusBadRequest, "refresh_token is required")
		return
	}
	if err := s.Store.RevokeRefreshFamily(r.Context(), auth.HashRefreshToken(req.RefreshToken)); err != nil {
		s.internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// changePassword replaces the caller's password, ends every login of the
// account and answers with tokens for a new one, so the client that made
// the change stays signed in and a stolen refresh token does not.
func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	var req passwordChange
	if err := decodeJSON(w, r, authBodyLimit, &req); err != nil {
		badRequest(w, err)
		return
	}
	if req.NewPassword == req.CurrentPassword {
		writeError(w, http.StatusBadRequest, "new_password must differ from current_password")
		return
	}
	u, err := s.Store.UserByID(r.Context(), userIDFrom(r.Context()))
	if err == nil {
		// The access token alone is not enough: whoever holds a leaked one
		// could otherwise lock the owner out for good.
		err = auth.CheckPassword(u.PasswordHash, req.CurrentPassword)
	}
	if err == nil {
		var hash string
		if hash, err = auth.HashPassword(req.NewPassword); err == nil {
			err = s.Store.ChangePassword(r.Context(), u.ID, u.PasswordHash, hash)
		}
	}
	switch {
	case errors.Is(err, auth.ErrWeakPassword):
		writeError(w, http.StatusBadRequest, "new "+err.Error())
		return
	case errors.Is(err, auth.ErrBadCredentials), errors.Is(err, store.ErrNotFound):
		// Not found means the account is gone or its password was changed
		// in the meantime; either way what was sent is no longer current.
		// 403 and not 401: the bearer token itself was fine.
		writeError(w, http.StatusForbidden, "current password is incorrect")
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	resp, err := s.issueTokens(r.Context(), u.ID)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// deleteAccount removes the caller's account and everything it owns. It
// is a POST because it needs a body, which proxies may drop from a DELETE.
func (s *Server) deleteAccount(w http.ResponseWriter, r *http.Request) {
	var req accountDeletion
	if err := decodeJSON(w, r, authBodyLimit, &req); err != nil {
		badRequest(w, err)
		return
	}
	ctx := r.Context()
	u, err := s.Store.UserByID(ctx, userIDFrom(ctx))
	if err == nil {
		err = auth.CheckPassword(u.PasswordHash, req.Password)
	}
	var active []uuid.UUID
	if err == nil {
		active, err = s.Store.DeleteUser(ctx, u.ID, u.PasswordHash)
	}
	switch {
	case errors.Is(err, auth.ErrBadCredentials), errors.Is(err, store.ErrNotFound):
		// As in changePassword, not found means what was sent is no
		// longer current.
		writeError(w, http.StatusForbidden, "password is incorrect")
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	for _, id := range active {
		s.notifyCanceled(ctx, id)
	}
	s.Log.Info("account deleted", "request_id", requestIDFrom(ctx), "user_id", u.ID, "active_scans", len(active))
	w.WriteHeader(http.StatusNoContent)
}

// requireAuth rejects requests without a valid access token or API key
// and puts the caller's user ID in the request context.
func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return withBearer(func(w http.ResponseWriter, r *http.Request, token string) {
		if !auth.IsAPIKey(token) {
			s.serveLogin(w, r, token, next)
			return
		}
		id, err := s.Store.UseAPIKey(r.Context(), auth.HashAPIKey(token))
		if errors.Is(err, store.ErrNotFound) {
			invalidToken(w, "invalid or expired API key")
			return
		}
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		next(w, withUserID(r, id))
	})
}

// requireLogin is requireAuth for the routes that manage the account
// itself. It takes access tokens only, so a key that leaks from a CI job
// can reach scans but not list, delete or create keys.
func (s *Server) requireLogin(next http.HandlerFunc) http.HandlerFunc {
	return withBearer(func(w http.ResponseWriter, r *http.Request, token string) {
		if auth.IsAPIKey(token) {
			writeError(w, http.StatusForbidden, "API keys cannot manage the account; log in instead")
			return
		}
		s.serveLogin(w, r, token, next)
	})
}

// serveLogin calls next as the user an access token was issued to.
func (s *Server) serveLogin(w http.ResponseWriter, r *http.Request, token string, next http.HandlerFunc) {
	id, err := s.Tokens.Verify(token)
	if err != nil {
		invalidToken(w, err.Error())
		return
	}
	next(w, withUserID(r, id))
}

// withBearer passes on the bearer token of a request, or refuses the
// request if it has none.
func withBearer(next func(w http.ResponseWriter, r *http.Request, token string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="scanhub"`)
			writeError(w, http.StatusUnauthorized, "missing bearer token")
			return
		}
		next(w, r, token)
	}
}

// invalidToken refuses a bearer token that was sent but is not usable.
func invalidToken(w http.ResponseWriter, msg string) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="scanhub", error="invalid_token"`)
	writeError(w, http.StatusUnauthorized, msg)
}

func withUserID(r *http.Request, id uuid.UUID) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), userIDKey, id))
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
