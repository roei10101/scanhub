package worker

import (
	"context"
	"log/slog"
	"time"
)

// PurgeInterval is how often old finished scans are deleted.
const PurgeInterval = time.Hour

// Purger deletes finished scans older than a cutoff.
type Purger interface {
	PurgeFinished(ctx context.Context, cutoff time.Time) (int64, error)
}

// Purge deletes finished scans older than retention once at start and
// then every interval, until ctx is canceled. Running it on several
// workers at once is harmless: the delete is idempotent.
func Purge(ctx context.Context, st Purger, retention, interval time.Duration, log *slog.Logger) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		n, err := st.PurgeFinished(ctx, time.Now().Add(-retention))
		switch {
		case err != nil && ctx.Err() == nil:
			log.Error("purging old scans failed", "err", err)
		case n > 0:
			log.Info("purged old scans", "count", n, "retention", retention)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
