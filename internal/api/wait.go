package api

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
)

// MaxWait is the longest a request may wait for a scan to finish. The
// HTTP server's write timeout has to be longer.
const MaxWait = 20 * time.Second

const (
	// waitPoll is how often a waiting request checks the scan's status.
	waitPoll = 500 * time.Millisecond
	// maxWaiting bounds the waiting requests of one API instance, so they
	// cannot grow into an unbounded load on the database. Requests over it
	// are answered at once with the scan as it is, which clients have to
	// handle anyway because a wait can also run out.
	maxWaiting = 200
)

// queryWait reads the wait parameter: whole seconds, at most MaxWait. No
// parameter means no waiting.
func queryWait(r *http.Request) (time.Duration, error) {
	q := r.URL.Query()
	if !q.Has("wait") {
		return 0, nil
	}
	limit := int(MaxWait / time.Second)
	n, err := strconv.Atoi(q.Get("wait"))
	if err != nil || n < 0 || n > limit {
		return 0, fmt.Errorf("wait must be a number of seconds between 0 and %d", limit)
	}
	return time.Duration(n) * time.Second, nil
}

// awaitFinish returns once the scan has finished, wait has passed, ctx is
// done or the server is shutting down. Only a failed lookup is an error;
// the caller reads the scan to learn how far it got.
//
// It polls rather than listening for a message from the worker: a scan
// can finish in several places (worker, cancel, recovery) and the row is
// the one thing all of them update.
func (s *Server) awaitFinish(ctx context.Context, userID, id uuid.UUID, wait time.Duration) error {
	defer s.waiting.Add(-1)
	if s.waiting.Add(1) > maxWaiting {
		return nil
	}
	timeout := time.NewTimer(wait)
	defer timeout.Stop()
	poll := time.NewTicker(waitPoll)
	defer poll.Stop()
	for {
		status, err := s.Store.ScanStatus(ctx, userID, id)
		if err != nil || status.Finished() {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.Draining:
			return nil
		case <-timeout.C:
			return nil
		case <-poll.C:
		}
	}
}
