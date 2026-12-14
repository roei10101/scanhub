package worker

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/roei10101/scanhub/internal/metrics"
	"github.com/roei10101/scanhub/internal/queue"
	"github.com/roei10101/scanhub/internal/store"
)

// RecoverInterval is how often a worker looks for jobs left behind by
// workers that died.
const RecoverInterval = 15 * time.Second

// PromoteInterval is how often a worker moves retries whose backoff has
// elapsed back onto the queue. It bounds how late a retry can start.
const PromoteInterval = time.Second

// Requeuer resets a scan that was running on a dead worker.
type Requeuer interface {
	RequeueScan(ctx context.Context, id uuid.UUID) error
}

// Maintain keeps this consumer's heartbeat fresh, releases delayed
// retries when they are due and periodically returns orphaned jobs to
// the queue. Recovered jobs are counted in m, which may be nil. It blocks
// until ctx is canceled.
func Maintain(ctx context.Context, q *queue.Queue, c *queue.Consumer, st Requeuer, m *metrics.Metrics, log *slog.Logger) {
	beat := time.NewTicker(queue.HeartbeatTTL / 3)
	defer beat.Stop()
	sweep := time.NewTicker(RecoverInterval)
	defer sweep.Stop()
	promote := time.NewTicker(PromoteInterval)
	defer promote.Stop()

	heartbeat := func() {
		if err := c.Heartbeat(ctx); err != nil && ctx.Err() == nil {
			log.Error("heartbeat failed", "err", err)
		}
	}
	heartbeat()

	for {
		select {
		case <-ctx.Done():
			return
		case <-beat.C:
			heartbeat()
		case <-promote.C:
			if _, err := q.PromoteDue(ctx, time.Now()); err != nil && ctx.Err() == nil {
				log.Error("promoting due retries failed", "err", err)
			}
		case <-sweep.C:
			n, err := q.RecoverStale(ctx, func(ctx context.Context, jobID string) error {
				return resetScan(ctx, st, jobID)
			})
			if err != nil && ctx.Err() == nil {
				log.Error("recovering orphaned jobs failed", "err", err)
			}
			m.JobsRecovered(n)
			if n > 0 {
				log.Warn("recovered jobs from a dead worker", "count", n)
			}
		}
	}
}

// resetScan puts a scan that was running back to queued so the
// recovered job can claim it again. A scan that already finished or
// was never running is fine to move as is: the claim will drop it.
func resetScan(ctx context.Context, st Requeuer, jobID string) error {
	id, err := uuid.Parse(jobID)
	if err != nil {
		// Not a scan ID, so there is no row to reset. Let it move; the
		// worker logs and drops malformed jobs.
		return nil //nolint:nilerr // intentional, see above
	}
	err = st.RequeueScan(ctx, id)
	if errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrNotFound) {
		return nil
	}
	return err
}
