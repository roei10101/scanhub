package store

import (
	"context"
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
