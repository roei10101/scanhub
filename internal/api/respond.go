// Package api implements the HTTP API.
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// problem is an RFC 9457 problem details body. Every error response
// uses it, so clients can handle errors in one place.
type problem struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Status int    `json:"status"`
	Detail string `json:"detail,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(problem{
		Type:   "about:blank",
		Title:  http.StatusText(status),
		Status: status,
		Detail: detail,
	})
}

// errBadRequest carries a message that is safe to return to the client.
type errBadRequest struct{ msg string }

func (e errBadRequest) Error() string { return e.msg }

// decodeJSON reads a single JSON object of at most maxBytes into dst and
// rejects unknown fields, so typos in a request fail loudly instead of
// being ignored.
func decodeJSON(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var tooBig *http.MaxBytesError
		switch {
		case errors.As(err, &tooBig):
			return errBadRequest{fmt.Sprintf("request body is larger than %d bytes", tooBig.Limit)}
		case errors.Is(err, io.EOF):
			return errBadRequest{"request body is empty"}
		default:
			return errBadRequest{"invalid JSON: " + err.Error()}
		}
	}
	if dec.More() {
		return errBadRequest{"request body must contain a single JSON object"}
	}
	return nil
}

// badRequest writes a 400 for decode errors or a 413 for oversized
// bodies, and a 500 for anything unexpected.
func badRequest(w http.ResponseWriter, err error) {
	var br errBadRequest
	if errors.As(err, &br) {
		writeError(w, http.StatusBadRequest, br.msg)
		return
	}
	writeError(w, http.StatusInternalServerError, "")
}
