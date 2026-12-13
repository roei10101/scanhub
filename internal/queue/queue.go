// Package queue is a small reliable job queue on Redis lists.
//
// Producers LPUSH job IDs onto a pending list. Each consumer atomically
// moves a job onto its own processing list with BLMOVE, runs it, and
// removes it with Ack. A job therefore always lives in exactly one
// list, and if a consumer dies mid-job the job is still sitting in that
// consumer's processing list where RecoverStale can find it.
//
// Consumers prove they are alive by refreshing a heartbeat key with a
// TTL. A processing list whose owner's heartbeat has expired belongs to
// a dead consumer and its jobs are handed back.
//
// Delivery is at least once. The queue carries only IDs; the database
// row is the source of truth and claiming it is idempotent.
package queue

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// HeartbeatTTL is how long a consumer counts as alive after its last
// heartbeat. Consumers refresh it at a third of this interval.
const HeartbeatTTL = 30 * time.Second

// ErrEmpty is returned by Dequeue when no job arrived before the timeout.
var ErrEmpty = errors.New("queue empty")

// Queue is a named job queue.
type Queue struct {
	rdb    *redis.Client
	prefix string
}

// New returns a queue whose keys all start with prefix.
func New(rdb *redis.Client, prefix string) *Queue {
	return &Queue{rdb: rdb, prefix: prefix}
}

func (q *Queue) pendingKey() string                   { return q.prefix + ":pending" }
func (q *Queue) processingKey(consumer string) string { return q.prefix + ":processing:" + consumer }
func (q *Queue) heartbeatKey(consumer string) string  { return q.prefix + ":consumer:" + consumer }

// Enqueue adds a job to the pending list.
func (q *Queue) Enqueue(ctx context.Context, id string) error {
	return q.rdb.LPush(ctx, q.pendingKey(), id).Err()
}

// Len returns the number of pending jobs.
func (q *Queue) Len(ctx context.Context) (int64, error) {
	return q.rdb.LLen(ctx, q.pendingKey()).Result()
}

// Consumer takes jobs off a queue. Each running worker needs a unique ID.
type Consumer struct {
	q  *Queue
	id string
}

// Consumer returns a consumer with the given unique ID.
func (q *Queue) Consumer(id string) *Consumer {
	return &Consumer{q: q, id: id}
}

// Heartbeat marks the consumer as alive for HeartbeatTTL.
func (c *Consumer) Heartbeat(ctx context.Context) error {
	return c.q.rdb.Set(ctx, c.q.heartbeatKey(c.id), time.Now().UTC().Format(time.RFC3339), HeartbeatTTL).Err()
}

// Dequeue blocks up to timeout for a job and moves it onto this
// consumer's processing list. It returns ErrEmpty on timeout.
func (c *Consumer) Dequeue(ctx context.Context, timeout time.Duration) (string, error) {
	id, err := c.q.rdb.BLMove(ctx, c.q.pendingKey(), c.q.processingKey(c.id), "RIGHT", "LEFT", timeout).Result()
	if errors.Is(err, redis.Nil) {
		return "", ErrEmpty
	}
	return id, err
}

// Ack removes a finished job from the processing list.
func (c *Consumer) Ack(ctx context.Context, id string) error {
	return c.q.rdb.LRem(ctx, c.q.processingKey(c.id), 1, id).Err()
}

// Stop removes the heartbeat so other consumers can recover this
// consumer's unfinished jobs right away instead of waiting for the TTL.
func (c *Consumer) Stop(ctx context.Context) error {
	return c.q.rdb.Del(ctx, c.q.heartbeatKey(c.id)).Err()
}

// RecoverStale finds processing lists owned by consumers whose heartbeat
// expired and returns their jobs to the pending list. Before each job is
// moved, prepare is called with its ID; if prepare fails, the job is
// left where it is and retried on the next call. It returns the number
// of jobs moved.
func (q *Queue) RecoverStale(ctx context.Context, prepare func(ctx context.Context, id string) error) (int, error) {
	var moved int
	iter := q.rdb.Scan(ctx, 0, q.processingKey("*"), 100).Iterator()
	for iter.Next(ctx) {
		key := iter.Val()
		consumer := key[len(q.processingKey("")):]
		alive, err := q.rdb.Exists(ctx, q.heartbeatKey(consumer)).Result()
		if err != nil {
			return moved, err
		}
		if alive == 1 {
			continue
		}
		for {
			id, err := q.rdb.LIndex(ctx, key, -1).Result()
			if errors.Is(err, redis.Nil) {
				break
			}
			if err != nil {
				return moved, err
			}
			if err := prepare(ctx, id); err != nil {
				return moved, fmt.Errorf("prepare job %s: %w", id, err)
			}
			if err := q.rdb.LMove(ctx, key, q.pendingKey(), "RIGHT", "LEFT").Err(); err != nil {
				return moved, err
			}
			moved++
		}
	}
	return moved, iter.Err()
}
