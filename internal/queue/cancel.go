package queue

import (
	"context"

	"github.com/redis/go-redis/v9"
)

func (q *Queue) cancelChannel() string { return q.prefix + ":cancel" }

// PublishCancel asks whichever worker is running the job to stop it.
//
// Delivery is best effort: Redis pub/sub does not keep messages for
// subscribers that are disconnected at the time. Callers must record the
// cancel somewhere durable first; this only makes the running worker
// notice sooner than when it tries to store the outcome.
func (q *Queue) PublishCancel(ctx context.Context, id string) error {
	return q.rdb.Publish(ctx, q.cancelChannel(), id).Err()
}

// CancelListener receives job IDs sent with PublishCancel.
type CancelListener struct {
	ps *redis.PubSub
}

// ListenCancels subscribes to cancel requests. It returns once Redis has
// confirmed the subscription, so no request published after it returns
// is missed while the connection holds.
func (q *Queue) ListenCancels(ctx context.Context) (*CancelListener, error) {
	ps := q.rdb.Subscribe(ctx, q.cancelChannel())
	if _, err := ps.Receive(ctx); err != nil {
		_ = ps.Close()
		return nil, err
	}
	return &CancelListener{ps: ps}, nil
}

// Run calls handle with each canceled job ID until ctx is canceled or
// the listener is closed. The client reconnects and resubscribes on its
// own after a dropped connection.
func (l *CancelListener) Run(ctx context.Context, handle func(id string)) {
	ch := l.ps.Channel()
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			handle(msg.Payload)
		}
	}
}

// Close ends the subscription.
func (l *CancelListener) Close() error {
	return l.ps.Close()
}
