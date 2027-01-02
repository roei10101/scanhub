package store

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Callback is a finished scan whose callback has not been delivered yet.
type Callback struct {
	URL        string
	ScanID     uuid.UUID
	Kind       Kind
	Status     Status
	Error      string
	Attempts   int
	FinishedAt time.Time
}

// ClaimCallbacks returns up to limit callbacks that are due, the longest
// waiting first, and postpones each by lease. No other worker gets a
// claimed callback until then, so lease has to be longer than a delivery
// takes. End the claim with FinishCallback or PostponeCallback; if the
// worker dies first, the callback becomes due again.
func (s *Store) ClaimCallbacks(ctx context.Context, lease time.Duration, limit int) ([]Callback, error) {
	rows, err := s.pool.Query(ctx,
		`WITH due AS (
		     SELECT id FROM scans WHERE callback_due_at <= now()
		     ORDER BY callback_due_at LIMIT $2 FOR UPDATE SKIP LOCKED
		 )
		 UPDATE scans SET callback_due_at = now() + $1::interval
		 FROM due WHERE scans.id = due.id
		 RETURNING callback_url, scans.id, kind, status, coalesce(error, ''), attempts, finished_at`,
		lease, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Callback])
}

// FinishCallback records that the callback of a scan needs no further
// delivery, because it arrived or was given up. A scan that was deleted in
// the meantime is not an error.
func (s *Store) FinishCallback(ctx context.Context, scanID uuid.UUID) error {
	_, err := s.pool.Exec(ctx, `UPDATE scans SET callback_due_at = NULL WHERE id = $1`, scanID)
	return err
}

// PostponeCallback ends a claim without giving the callback up: it becomes
// due again after delay. A scan that was deleted in the meantime is not an
// error.
func (s *Store) PostponeCallback(ctx context.Context, scanID uuid.UUID, delay time.Duration) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE scans SET callback_due_at = now() + $2::interval WHERE id = $1`, scanID, delay)
	return err
}

// ErrNoCallback is returned when a callback is asked for again on a scan
// that was submitted without a callback URL.
var ErrNoCallback = errors.New("scan has no callback")

// RedeliverCallback makes the callback of a finished scan due now, whether
// it was delivered, given up or is waiting for a later try. It returns
// ErrNoCallback for a scan without a callback URL, and ErrConflict for one
// that is unfinished or canceled and so has nothing to announce.
func (s *Store) RedeliverCallback(ctx context.Context, userID, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE scans SET callback_due_at = now()
		 WHERE id = $1 AND user_id = $2 AND callback_url IS NOT NULL
		   AND status IN ('succeeded', 'failed')`, id, userID)
	if err != nil || tag.RowsAffected() > 0 {
		return err
	}
	var hasURL bool
	err = s.pool.QueryRow(ctx,
		`SELECT callback_url IS NOT NULL FROM scans WHERE id = $1 AND user_id = $2`, id, userID).Scan(&hasURL)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return ErrNotFound
	case err != nil:
		return err
	case !hasURL:
		return ErrNoCallback
	}
	return ErrConflict
}
