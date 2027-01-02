package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/roei10101/scanhub/internal/scanner"
	"github.com/roei10101/scanhub/internal/store"
	"github.com/roei10101/scanhub/internal/webhook"
)

const (
	defaultPageSize = 20
	maxPageSize     = 100
)

type scanResponse struct {
	ID     uuid.UUID    `json:"id"`
	Kind   store.Kind   `json:"kind"`
	Status store.Status `json:"status"`
	// Input and Result are left out of summaries only. Elsewhere a scan
	// without a result has an explicit null.
	Input      json.RawMessage `json:"input,omitempty"`
	Result     json.RawMessage `json:"result,omitempty"`
	Error      string          `json:"error,omitempty"`
	Attempts   int             `json:"attempts"`
	CreatedAt  time.Time       `json:"created_at"`
	StartedAt  *time.Time      `json:"started_at"`
	FinishedAt *time.Time      `json:"finished_at"`
	// CallbackURL is left out for scans that have none.
	CallbackURL string `json:"callback_url,omitempty"`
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
		CallbackURL: s.CallbackURL,
	}
}

// toScanSummary is toScanResponse for scans listed without documents.
func toScanSummary(s store.Scan) scanResponse {
	resp := toScanResponse(s)
	resp.Input, resp.Result = nil, nil
	return resp
}

type createScanRequest struct {
	Kind        string          `json:"kind"`
	Input       json.RawMessage `json:"input"`
	CallbackURL string          `json:"callback_url"`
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

	if req.CallbackURL != "" {
		if !s.Callbacks.Enabled {
			writeError(w, http.StatusUnprocessableEntity, "callback_url is not supported: callbacks are turned off on this server")
			return
		}
		if err := webhook.ValidateURL(req.CallbackURL, s.Callbacks.AllowPrivate); err != nil {
			writeError(w, http.StatusUnprocessableEntity, err.Error())
			return
		}
	}

	ctx := r.Context()
	newScan := store.NewScan{Kind: store.Kind(req.Kind), Input: req.Input, CallbackURL: req.CallbackURL}
	key := r.Header.Get(idempotencyHeader)
	var scan store.Scan
	var err error
	if key == "" {
		scan, err = s.Store.CreateScan(ctx, userIDFrom(ctx), newScan)
	} else {
		if msg := checkIdempotencyKey(key); msg != "" {
			writeError(w, http.StatusBadRequest, msg)
			return
		}
		var created bool
		scan, created, err = s.Store.CreateScanIdempotent(ctx, userIDFrom(ctx), newScan, key, requestHash(req))
		if errors.Is(err, store.ErrIdempotencyMismatch) {
			writeError(w, http.StatusUnprocessableEntity, "Idempotency-Key was already used with a different request")
			return
		}
		if err == nil && !created {
			// A retry: report the scan the first request started, as it
			// is now, without queueing it again.
			w.Header().Set("Idempotent-Replayed", "true")
			w.Header().Set("Location", "/v1/scans/"+scan.ID.String())
			writeJSON(w, http.StatusOK, toScanResponse(scan))
			return
		}
	}
	if errors.Is(err, store.ErrUserGone) {
		invalidToken(w, err.Error())
		return
	}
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

// idempotencyHeader lets a client retry POST /v1/scans safely: the same
// key from the same user returns the scan the first request created.
const idempotencyHeader = "Idempotency-Key"

// maxIdempotencyKey bounds the stored key; a UUID needs 36 characters.
const maxIdempotencyKey = 255

// checkIdempotencyKey returns a problem detail for an unusable key, or "".
func checkIdempotencyKey(key string) string {
	if len(key) > maxIdempotencyKey {
		return fmt.Sprintf("Idempotency-Key must be at most %d characters", maxIdempotencyKey)
	}
	for _, c := range []byte(key) {
		if c < 0x21 || c > 0x7e {
			return "Idempotency-Key must be printable ASCII without spaces"
		}
	}
	return ""
}

// requestHash fingerprints a create request so a reused key can be told
// apart from a retry. Insignificant whitespace in the input is ignored;
// object key order is not, which matches what a retry sends.
func requestHash(req createScanRequest) []byte {
	var compact bytes.Buffer
	if err := json.Compact(&compact, req.Input); err != nil {
		compact.Reset()
		compact.Write(req.Input)
	}
	h := sha256.New()
	h.Write([]byte(req.Kind))
	h.Write([]byte{0})
	h.Write(compact.Bytes())
	h.Write([]byte{0})
	h.Write([]byte(req.CallbackURL))
	return h.Sum(nil)
}

func (s *Server) kinds() []string {
	out := make([]string, 0, len(s.Runners))
	for k := range s.Runners {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

var (
	allKinds    = []store.Kind{store.KindToolsentry, store.KindInjecteval}
	allStatuses = []store.Status{
		store.StatusQueued, store.StatusRunning, store.StatusSucceeded,
		store.StatusFailed, store.StatusCanceled,
	}
)

// queryEnum reads a list-valued query parameter. Values may be repeated
// (?status=a&status=b) or comma-separated (?status=a,b); each must be
// one of allowed. Duplicates are dropped.
func queryEnum[T ~string](r *http.Request, name string, allowed []T) ([]T, error) {
	var out []T
	for _, raw := range r.URL.Query()[name] {
		for _, v := range strings.Split(raw, ",") {
			t := T(strings.TrimSpace(v))
			if !slices.Contains(allowed, t) {
				return nil, fmt.Errorf("%s must be one of %s", name, joinEnum(allowed))
			}
			if !slices.Contains(out, t) {
				out = append(out, t)
			}
		}
	}
	return out, nil
}

func joinEnum[T ~string](values []T) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = string(v)
	}
	return strings.Join(parts, ", ")
}

type listScansResponse struct {
	Scans      []scanResponse `json:"scans"`
	NextCursor string         `json:"next_cursor,omitempty"`
}

// queryView reads the view parameter of a listing: "full", the default, or
// "summary" for scans without their input and result.
func queryView(r *http.Request) (summary bool, err error) {
	q := r.URL.Query()
	if !q.Has("view") {
		return false, nil
	}
	switch q.Get("view") {
	case "full":
		return false, nil
	case "summary":
		return true, nil
	}
	return false, errors.New("view must be one of full, summary")
}

func (s *Server) listScans(w http.ResponseWriter, r *http.Request) {
	limit := defaultPageSize
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxPageSize {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("limit must be between 1 and %d", maxPageSize))
			return
		}
		limit = n
	}
	var filter store.ScanFilter
	var err error
	if filter.Kinds, err = queryEnum(r, "kind", allKinds); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if filter.Statuses, err = queryEnum(r, "status", allStatuses); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if filter.Summary, err = queryView(r); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx := r.Context()
	page, err := s.Store.ListScans(ctx, userIDFrom(ctx), filter, r.URL.Query().Get("cursor"), limit)
	if errors.Is(err, store.ErrBadCursor) {
		writeError(w, http.StatusBadRequest, "cursor is invalid")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	convert := toScanResponse
	if filter.Summary {
		convert = toScanSummary
	}
	resp := listScansResponse{Scans: make([]scanResponse, 0, len(page.Scans)), NextCursor: page.Next}
	for _, sc := range page.Scans {
		resp.Scans = append(resp.Scans, convert(sc))
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) getScan(w http.ResponseWriter, r *http.Request) {
	id, ok := scanID(w, r)
	if !ok {
		return
	}
	wait, err := queryWait(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx := r.Context()
	if wait > 0 {
		err = s.awaitFinish(ctx, userIDFrom(ctx), id, wait)
	}
	if ctx.Err() != nil {
		return // the client gave up waiting
	}
	var scan store.Scan
	if err == nil {
		scan, err = s.Store.GetScan(ctx, userIDFrom(ctx), id)
	}
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "scan not found")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toScanResponse(scan))
}

func (s *Server) deleteScan(w http.ResponseWriter, r *http.Request) {
	id, ok := scanID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	err := s.Store.DeleteScan(ctx, userIDFrom(ctx), id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "scan not found")
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "scan has not finished, cancel it first")
	case err != nil:
		s.internalError(w, r, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) cancelScan(w http.ResponseWriter, r *http.Request) {
	id, ok := scanID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	scan, err := s.Store.CancelScan(ctx, userIDFrom(ctx), id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "scan not found")
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "scan has already finished")
	case err != nil:
		s.internalError(w, r, err)
	default:
		s.notifyCanceled(ctx, id)
		writeJSON(w, http.StatusOK, toScanResponse(scan))
	}
}

// redeliverCallback has a worker send the scan's callback again. The answer
// is 202 because the delivery happens later and may still fail.
func (s *Server) redeliverCallback(w http.ResponseWriter, r *http.Request) {
	id, ok := scanID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	err := s.redeliver(ctx, userIDFrom(ctx), id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "scan not found")
	case errors.Is(err, store.ErrNoCallback):
		writeError(w, http.StatusConflict, "scan was submitted without a callback_url")
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "only scans that succeeded or failed have a callback to send")
	case errors.Is(err, errCallbacksOff):
		writeError(w, http.StatusConflict, "callbacks are turned off on this server")
	case err != nil:
		s.internalError(w, r, err)
	default:
		w.WriteHeader(http.StatusAccepted)
	}
}

var errCallbacksOff = errors.New("callbacks are turned off")

// redeliver refuses while callbacks are off: no worker would send this one,
// and it would go out unannounced once they are turned on again.
func (s *Server) redeliver(ctx context.Context, userID, id uuid.UUID) error {
	if !s.Callbacks.Enabled {
		if _, err := s.Store.ScanStatus(ctx, userID, id); err != nil {
			return err
		}
		return errCallbacksOff
	}
	return s.Store.RedeliverCallback(ctx, userID, id)
}

// notifyCanceled asks the workers to stop the scan in case one is
// running it. The scan may have been queued, or a worker may have
// claimed it a moment ago, so the message is sent either way; workers
// ignore jobs they do not hold. A failed publish is only logged: the
// row is already canceled or deleted, and the worker drops the attempt's outcome
// when it tries to store it.
func (s *Server) notifyCanceled(ctx context.Context, id uuid.UUID) {
	if s.Cancels == nil {
		return
	}
	if err := s.Cancels.PublishCancel(ctx, id.String()); err != nil {
		s.Log.Warn("could not notify workers of a cancel", "scan_id", id, "err", err)
	}
}

func scanID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		// A malformed ID cannot exist, so this is a 404 like any other
		// unknown scan rather than a 400 that hints at the format.
		writeError(w, http.StatusNotFound, "scan not found")
		return uuid.Nil, false
	}
	return id, true
}
