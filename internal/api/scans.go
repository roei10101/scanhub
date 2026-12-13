package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/roei10101/scanhub/internal/scanner"
	"github.com/roei10101/scanhub/internal/store"
)

type scanResponse struct {
	ID         uuid.UUID       `json:"id"`
	Kind       store.Kind      `json:"kind"`
	Status     store.Status    `json:"status"`
	Input      json.RawMessage `json:"input"`
	Result     json.RawMessage `json:"result"`
	Error      string          `json:"error,omitempty"`
	Attempts   int             `json:"attempts"`
	CreatedAt  time.Time       `json:"created_at"`
	StartedAt  *time.Time      `json:"started_at"`
	FinishedAt *time.Time      `json:"finished_at"`
}

func toScanResponse(s store.Scan) scanResponse {
	result := s.Result
	if result == nil {
		result = json.RawMessage("null")
	}
	return scanResponse{
		ID: s.ID, Kind: s.Kind, Status: s.Status, Input: s.Input, Result: result,
		Error: s.Error, Attempts: s.Attempts,
		CreatedAt: s.CreatedAt, StartedAt: s.StartedAt, FinishedAt: s.FinishedAt,
	}
}

type createScanRequest struct {
	Kind  string          `json:"kind"`
	Input json.RawMessage `json:"input"`
}

func (s *Server) createScan(w http.ResponseWriter, r *http.Request) {
	var req createScanRequest
	// Leave room for the envelope around the input itself.
	if err := decodeJSON(w, r, s.MaxInputBytes+1024, &req); err != nil {
		badRequest(w, err)
		return
	}
	runner, ok := s.Runners[req.Kind]
	if !ok {
		writeError(w, http.StatusUnprocessableEntity, fmt.Sprintf("kind must be one of %v", s.kinds()))
		return
	}
	if len(req.Input) == 0 {
		writeError(w, http.StatusUnprocessableEntity, "input is required")
		return
	}
	if int64(len(req.Input)) > s.MaxInputBytes {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("input is larger than %d bytes", s.MaxInputBytes))
		return
	}
	var inputErr *scanner.InputError
	if err := runner.Validate(req.Input); errors.As(err, &inputErr) {
		writeError(w, http.StatusUnprocessableEntity, inputErr.Msg)
		return
	} else if err != nil {
		s.internalError(w, r, err)
		return
	}

	ctx := r.Context()
	scan, err := s.Store.CreateScan(ctx, userIDFrom(ctx), store.Kind(req.Kind), req.Input)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if err := s.Queue.Enqueue(ctx, scan.ID.String()); err != nil {
		// Without this the scan would sit in "queued" forever. Failing it
		// keeps the record honest and tells the client to try again.
		s.Log.Error("enqueue failed", "request_id", requestIDFrom(ctx), "scan_id", scan.ID, "err", err)
		if err := s.Store.AbandonScan(ctx, scan.ID, "could not be queued, please retry"); err != nil {
			s.Log.Error("abandon scan failed", "scan_id", scan.ID, "err", err)
		}
		writeError(w, http.StatusServiceUnavailable, "the job queue is unavailable, please retry")
		return
	}
	w.Header().Set("Location", "/v1/scans/"+scan.ID.String())
	writeJSON(w, http.StatusAccepted, toScanResponse(scan))
}

func (s *Server) kinds() []string {
	out := make([]string, 0, len(s.Runners))
	for k := range s.Runners {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
