package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/roei10101/scanhub/internal/auth"
	"github.com/roei10101/scanhub/internal/store"
)

const maxKeyNameLen = 64

type createAPIKeyRequest struct {
	Name      string     `json:"name"`
	Password  string     `json:"password"`
	ExpiresAt *time.Time `json:"expires_at"`
}

type apiKeyResponse struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
	Hint string    `json:"hint"`
	// Key is the secret itself, present only in the answer that creates it.
	Key        string     `json:"key,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  *time.Time `json:"expires_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

func toAPIKeyResponse(k store.APIKey) apiKeyResponse {
	return apiKeyResponse{
		ID: k.ID, Name: k.Name, Hint: k.Hint,
		CreatedAt: k.CreatedAt, ExpiresAt: k.ExpiresAt, LastUsedAt: k.LastUsedAt,
	}
}

func validKeyName(s string) bool {
	return s != "" && utf8.RuneCountInString(s) <= maxKeyNameLen &&
		!strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) })
}

// createAPIKey answers with a new key. It takes the password because a
// key can outlive the access token by years: a leaked token should not be
// enough to turn minutes of access into a permanent one.
func (s *Server) createAPIKey(w http.ResponseWriter, r *http.Request) {
	var req createAPIKeyRequest
	if err := decodeJSON(w, r, authBodyLimit, &req); err != nil {
		badRequest(w, err)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if !validKeyName(req.Name) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("name must be 1 to %d printable characters", maxKeyNameLen))
		return
	}
	if req.ExpiresAt != nil && !req.ExpiresAt.After(time.Now()) {
		writeError(w, http.StatusBadRequest, "expires_at must be in the future")
		return
	}
	ctx := r.Context()
	u, err := s.Store.UserByID(ctx, userIDFrom(ctx))
	if err == nil {
		err = auth.CheckPassword(u.PasswordHash, req.Password)
	}
	key := auth.NewAPIKey()
	var created store.APIKey
	if err == nil {
		created, err = s.Store.CreateAPIKey(ctx, u.ID, u.PasswordHash, store.NewAPIKey{
			Name: req.Name, Hint: key.Hint, Hash: key.Hash, ExpiresAt: req.ExpiresAt,
		})
	}
	switch {
	case errors.Is(err, auth.ErrBadCredentials), errors.Is(err, store.ErrNotFound):
		// As in changePassword, not found means what was sent is no
		// longer current.
		writeError(w, http.StatusForbidden, "password is incorrect")
		return
	case errors.Is(err, store.ErrTooManyAPIKeys):
		writeError(w, http.StatusConflict,
			fmt.Sprintf("an account can have %d API keys; delete one first", store.MaxAPIKeys))
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	resp := toAPIKeyResponse(created)
	resp.Key = key.Secret
	writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) listAPIKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := s.Store.ListAPIKeys(r.Context(), userIDFrom(r.Context()))
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	// Not nil, so an account without keys gets [] and not null.
	out := make([]apiKeyResponse, 0, len(keys))
	for _, k := range keys {
		out = append(out, toAPIKeyResponse(k))
	}
	writeJSON(w, http.StatusOK, map[string]any{"api_keys": out})
}

func (s *Server) deleteAPIKey(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err == nil {
		err = s.Store.DeleteAPIKey(r.Context(), userIDFrom(r.Context()), id)
	} else {
		// As in scanID, a malformed ID is just one that does not exist.
		err = store.ErrNotFound
	}
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "API key not found")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
