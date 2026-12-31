package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Kind names the scanner a scan runs.
type Kind string

// Supported scan kinds.
const (
	KindToolsentry Kind = "toolsentry"
	KindInjecteval Kind = "injecteval"
)

// Status is where a scan is in its lifecycle:
//
//	queued -> running -> succeeded | failed
//	queued | running -> canceled
type Status string

// Scan statuses.
const (
	StatusQueued    Status = "queued"
	StatusRunning   Status = "running"
	StatusSucceeded Status = "succeeded"
	StatusFailed    Status = "failed"
	StatusCanceled  Status = "canceled"
)

// Finished reports whether s is final: the scan will not change again.
func (s Status) Finished() bool {
	return s == StatusSucceeded || s == StatusFailed || s == StatusCanceled
}

// ErrConflict is returned when a scan is not in a state that allows the
// requested transition, such as canceling a scan that already finished.
var ErrConflict = errors.New("scan is not in a state that allows this")

// ErrIdempotencyMismatch is returned when an idempotency key is reused
// with a different request.
var ErrIdempotencyMismatch = errors.New("idempotency key was already used with a different request")

// Scan is one job and, once finished, its result.
type Scan struct {
	ID         uuid.UUID
	UserID     uuid.UUID
	Kind       Kind
	Status     Status
	Input      json.RawMessage
	Result     json.RawMessage
	Error      string
	Attempts   int
	CreatedAt  time.Time
	StartedAt  *time.Time
	FinishedAt *time.Time
	// CallbackURL is empty when the client asked for no notification.
	CallbackURL string
}

const scanColumns = `id, user_id, kind, status, input, result, coalesce(error, ''),
	attempts, created_at, started_at, finished_at, coalesce(callback_url, '')`

// summaryColumns is scanColumns without the two documents. They can be
// megabytes each, and Postgres does not read them from TOAST storage
// unless the query names them.
const summaryColumns = `id, user_id, kind, status, NULL::jsonb, NULL::jsonb, coalesce(error, ''),
	attempts, created_at, started_at, finished_at, coalesce(callback_url, '')`

func scanRow(row pgx.Row) (Scan, error) {
	var s Scan
	err := row.Scan(&s.ID, &s.UserID, &s.Kind, &s.Status, &s.Input, &s.Result, &s.Error,
		&s.Attempts, &s.CreatedAt, &s.StartedAt, &s.FinishedAt, &s.CallbackURL)
	if errors.Is(err, pgx.ErrNoRows) {
		return Scan{}, ErrNotFound
	}
	return s, err
}

// NewScan is what a client submits to start a scan.
type NewScan struct {
	Kind  Kind
	Input json.RawMessage
	// CallbackURL is notified when the scan finishes. Empty means none.
	CallbackURL string
}

// CreateScan stores a new queued scan. It returns ErrUserGone if the
// account does not exist.
func (s *Store) CreateScan(ctx context.Context, userID uuid.UUID, n NewScan) (Scan, error) {
	scan, err := scanRow(s.pool.QueryRow(ctx,
		`INSERT INTO scans (user_id, kind, input, callback_url)
		 VALUES ($1, $2, $3, nullif($4, '')) RETURNING `+scanColumns,
		userID, n.Kind, n.Input, n.CallbackURL))
	if hasCode(err, foreignKeyViolation) {
		return Scan{}, ErrUserGone
	}
	return scan, err
}

// CreateScanIdempotent stores a new queued scan under an idempotency key,
// unless the user already created one with that key. created reports
// which happened. Reusing a key with a different requestHash returns
// ErrIdempotencyMismatch. The insert is atomic, so two concurrent requests
// with the same key get the same scan.
func (s *Store) CreateScanIdempotent(ctx context.Context, userID uuid.UUID, n NewScan, key string, requestHash []byte) (scan Scan, created bool, err error) {
	// Two rounds at most: the scan a key points to can be purged between
	// the insert and the lookup, and then the insert succeeds next time.
	for range 2 {
		scan, err = scanRow(s.pool.QueryRow(ctx,
			`INSERT INTO scans (user_id, kind, input, callback_url, idempotency_key, request_hash)
			 VALUES ($1, $2, $3, nullif($4, ''), $5, $6)
			 ON CONFLICT (user_id, idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING
			 RETURNING `+scanColumns,
			userID, n.Kind, n.Input, n.CallbackURL, key, requestHash))
		if err == nil {
			return scan, true, nil
		}
		if hasCode(err, foreignKeyViolation) {
			return Scan{}, false, ErrUserGone
		}
		if !errors.Is(err, ErrNotFound) {
			return Scan{}, false, err
		}

		// The key exists: return the scan it created, if the request matches.
		var stored []byte
		err = s.pool.QueryRow(ctx,
			`SELECT `+scanColumns+`, request_hash FROM scans
			 WHERE user_id = $1 AND idempotency_key = $2`, userID, key).
			Scan(&scan.ID, &scan.UserID, &scan.Kind, &scan.Status, &scan.Input, &scan.Result, &scan.Error,
				&scan.Attempts, &scan.CreatedAt, &scan.StartedAt, &scan.FinishedAt, &scan.CallbackURL, &stored)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return Scan{}, false, err
		}
		if !bytes.Equal(stored, requestHash) {
			return Scan{}, false, ErrIdempotencyMismatch
		}
		return scan, false, nil
	}
	return Scan{}, false, errors.New("idempotency key lookup kept racing with purges")
}

// GetScan returns a scan owned by userID.
func (s *Store) GetScan(ctx context.Context, userID, id uuid.UUID) (Scan, error) {
	return scanRow(s.pool.QueryRow(ctx,
		`SELECT `+scanColumns+` FROM scans WHERE id = $1 AND user_id = $2`, id, userID))
}

// ScanStatus returns only the status of a scan owned by userID. Unlike
// GetScan it does not read the input and result, which can be megabytes,
// so it is cheap enough to call repeatedly.
func (s *Store) ScanStatus(ctx context.Context, userID, id uuid.UUID) (Status, error) {
	var status Status
	err := s.pool.QueryRow(ctx,
		`SELECT status FROM scans WHERE id = $1 AND user_id = $2`, id, userID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return status, err
}

// Page is a slice of results plus the cursor for the next slice. Next
// is empty on the last page.
type Page struct {
	Scans []Scan
	Next  string
}

// ScanFilter narrows ListScans. A nil or empty field matches every
// value; several values in one field match any of them.
type ScanFilter struct {
	Kinds    []Kind
	Statuses []Status
	// Summary leaves Input and Result nil in the scans returned. It does
	// not change which scans match.
	Summary bool
}

// ListScans returns userID's scans that match f, newest first. It uses
// keyset pagination on (created_at, id), so pages stay stable while new
// scans are inserted and deep pages cost the same as the first.
func (s *Store) ListScans(ctx context.Context, userID uuid.UUID, f ScanFilter, cursor string, limit int) (Page, error) {
	after, err := decodeCursor(cursor)
	if err != nil {
		return Page{}, err
	}
	// Fetch one extra row to learn whether another page exists.
	args := []any{userID, limit + 1}
	columns := scanColumns
	if f.Summary {
		columns = summaryColumns
	}
	query := `SELECT ` + columns + ` FROM scans WHERE user_id = $1`
	if after != nil {
		args = append(args, after.CreatedAt, after.ID)
		query += fmt.Sprintf(` AND (created_at, id) < ($%d, $%d)`, len(args)-1, len(args))
	}
	if len(f.Kinds) > 0 {
		args = append(args, f.Kinds)
		query += fmt.Sprintf(` AND kind = ANY($%d)`, len(args))
	}
	if len(f.Statuses) > 0 {
		args = append(args, f.Statuses)
		query += fmt.Sprintf(` AND status = ANY($%d)`, len(args))
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT $2`

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return Page{}, err
	}
	scans, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Scan, error) { return scanRow(r) })
	if err != nil {
		return Page{}, err
	}

	var page Page
	if len(scans) > limit {
		scans = scans[:limit]
		last := scans[len(scans)-1]
		page.Next = encodeCursor(cursorKey{CreatedAt: last.CreatedAt, ID: last.ID})
	}
	page.Scans = scans
	return page, nil
}

// ClaimScan moves a queued scan to running and counts the attempt. It
// returns ErrConflict when the scan is no longer queued, for example
// because the user canceled it while it waited, so the worker can drop
// the job instead of running it.
func (s *Store) ClaimScan(ctx context.Context, id uuid.UUID) (Scan, error) {
	sc, err := scanRow(s.pool.QueryRow(ctx,
		`UPDATE scans SET status = 'running', started_at = now(), attempts = attempts + 1
		 WHERE id = $1 AND status = 'queued' RETURNING `+scanColumns, id))
	if errors.Is(err, ErrNotFound) {
		return Scan{}, s.missingOrConflict(ctx, id)
	}
	return sc, err
}

// CompleteScan stores the result of a running scan.
func (s *Store) CompleteScan(ctx context.Context, id uuid.UUID, result json.RawMessage) error {
	return s.finish(ctx, id, StatusSucceeded, result, "")
}

// FailScan marks a running scan as failed with a message for the user.
func (s *Store) FailScan(ctx context.Context, id uuid.UUID, msg string) error {
	return s.finish(ctx, id, StatusFailed, nil, msg)
}

// finish stores the outcome of a running scan. If the scan has a callback,
// the same update makes it due, so neither exists without the other.
func (s *Store) finish(ctx context.Context, id uuid.UUID, status Status, result json.RawMessage, msg string) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE scans SET status = $2, result = $3, error = nullif($4, ''), finished_at = now(),
		        callback_due_at = CASE WHEN callback_url IS NOT NULL THEN now() END
		 WHERE id = $1 AND status = 'running'`, id, status, result, msg)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return s.missingOrConflict(ctx, id)
	}
	return nil
}

// RequeueScan puts a running scan back in the queue after a transient
// failure so another attempt can claim it.
func (s *Store) RequeueScan(ctx context.Context, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE scans SET status = 'queued', started_at = NULL WHERE id = $1 AND status = 'running'`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return s.missingOrConflict(ctx, id)
	}
	return nil
}

// CancelScan cancels a scan that is queued or running and returns
// ErrConflict once it has finished. The row is final from here on: a
// worker still running the scan fails to store its outcome and drops
// the job, so stopping the scanner process early only saves work.
func (s *Store) CancelScan(ctx context.Context, userID, id uuid.UUID) (Scan, error) {
	sc, err := scanRow(s.pool.QueryRow(ctx,
		`UPDATE scans SET status = 'canceled', finished_at = now()
		 WHERE id = $1 AND user_id = $2 AND status IN ('queued', 'running') RETURNING `+scanColumns, id, userID))
	if errors.Is(err, ErrNotFound) {
		if _, getErr := s.GetScan(ctx, userID, id); getErr != nil {
			return Scan{}, getErr
		}
		return Scan{}, ErrConflict
	}
	return sc, err
}

// DeleteScan removes a finished scan with its input and result. It
// returns ErrConflict while the scan is queued or running, so a job in
// flight always has a row to report to. The scan's idempotency key goes
// with it.
func (s *Store) DeleteScan(ctx context.Context, userID, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM scans
		 WHERE id = $1 AND user_id = $2 AND status IN ('succeeded', 'failed', 'canceled')`, id, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		if _, err := s.GetScan(ctx, userID, id); err != nil {
			return err
		}
		return ErrConflict
	}
	return nil
}

// missingOrConflict tells apart "no such scan" from "wrong state" after
// a conditional update matched no rows.
func (s *Store) missingOrConflict(ctx context.Context, id uuid.UUID) error {
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM scans WHERE id = $1)`, id).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrNotFound
	}
	return ErrConflict
}

// AbandonScan fails a scan that never reached the queue, for example
// because Redis was down when it was submitted. Its idempotency key is
// released: the failure was not the client's, so a retry with the same
// key should start a new scan rather than replay this one.
func (s *Store) AbandonScan(ctx context.Context, id uuid.UUID, msg string) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE scans SET status = 'failed', error = $2, finished_at = now(),
		        idempotency_key = NULL, request_hash = NULL
		 WHERE id = $1 AND status = 'queued'`, id, msg)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return s.missingOrConflict(ctx, id)
	}
	return nil
}

// PurgeFinished deletes scans that reached a final state before cutoff
// and reports how many it removed. Queued and running scans are never
// touched, however old.
func (s *Store) PurgeFinished(ctx context.Context, cutoff time.Time) (int64, error) {
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM scans
		 WHERE status IN ('succeeded', 'failed', 'canceled') AND finished_at < $1`, cutoff)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
