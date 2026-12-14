package queue

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func newQueue(t *testing.T) (*Queue, *redis.Client) {
	t.Helper()
	url := os.Getenv("SCANHUB_TEST_REDIS_URL")
	if url == "" {
		t.Skip("set SCANHUB_TEST_REDIS_URL to run Redis tests")
	}
	opts, err := redis.ParseURL(url)
	if err != nil {
		t.Fatal(err)
	}
	rdb := redis.NewClient(opts)
	buf := make([]byte, 6)
	_, _ = rand.Read(buf)
	prefix := "test:" + hex.EncodeToString(buf)
	t.Cleanup(func() {
		ctx := context.Background()
		keys, _ := rdb.Keys(ctx, prefix+":*").Result()
		if len(keys) > 0 {
			rdb.Del(ctx, keys...)
		}
		rdb.Close()
	})
	return New(rdb, prefix), rdb
}

func TestEnqueueDequeueAck(t *testing.T) {
	q, rdb := newQueue(t)
	ctx := context.Background()
	c := q.Consumer("w1")

	for _, id := range []string{"a", "b"} {
		if err := q.Enqueue(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	got, err := c.Dequeue(ctx, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if got != "a" {
		t.Errorf("got %q, want FIFO order starting with a", got)
	}
	if n := rdb.LLen(ctx, q.processingKey("w1")).Val(); n != 1 {
		t.Errorf("processing list has %d jobs, want 1", n)
	}
	if err := c.Ack(ctx, got); err != nil {
		t.Fatal(err)
	}
	if n := rdb.LLen(ctx, q.processingKey("w1")).Val(); n != 0 {
		t.Errorf("processing list has %d jobs after ack, want 0", n)
	}
}

func TestDequeueTimesOut(t *testing.T) {
	q, _ := newQueue(t)
	_, err := q.Consumer("w1").Dequeue(context.Background(), 100*time.Millisecond)
	if !errors.Is(err, ErrEmpty) {
		t.Errorf("got %v, want ErrEmpty", err)
	}
}

func TestRecoverStaleSkipsLiveConsumers(t *testing.T) {
	q, _ := newQueue(t)
	ctx := context.Background()
	live, dead := q.Consumer("live"), q.Consumer("dead")
	if err := live.Heartbeat(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"j1", "j2", "j3"} {
		_ = q.Enqueue(ctx, id)
	}
	if _, err := live.Dequeue(ctx, time.Second); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := dead.Dequeue(ctx, time.Second); err != nil {
			t.Fatal(err)
		}
	}

	var prepared []string
	moved, err := q.RecoverStale(ctx, func(_ context.Context, id string) error {
		prepared = append(prepared, id)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if moved != 2 || len(prepared) != 2 {
		t.Errorf("moved %d (prepared %v), want the dead consumer's 2 jobs", moved, prepared)
	}
	if n, _ := q.Len(ctx); n != 2 {
		t.Errorf("pending has %d jobs, want 2", n)
	}
}

func TestRecoverStaleKeepsJobWhenPrepareFails(t *testing.T) {
	q, rdb := newQueue(t)
	ctx := context.Background()
	_ = q.Enqueue(ctx, "j1")
	if _, err := q.Consumer("dead").Dequeue(ctx, time.Second); err != nil {
		t.Fatal(err)
	}
	_, err := q.RecoverStale(ctx, func(context.Context, string) error { return errors.New("db down") })
	if err == nil {
		t.Fatal("expected the prepare error")
	}
	if n := rdb.LLen(ctx, q.processingKey("dead")).Val(); n != 1 {
		t.Errorf("job left the processing list although prepare failed")
	}
}

func TestDelayedJobWaitsUntilDue(t *testing.T) {
	q, _ := newQueue(t)
	ctx := context.Background()
	due := time.Now().Add(time.Minute)
	if err := q.EnqueueAt(ctx, "later", due); err != nil {
		t.Fatal(err)
	}

	if moved, err := q.PromoteDue(ctx, due.Add(-time.Second)); err != nil || moved != 0 {
		t.Fatalf("promoted %d jobs before they were due (err %v)", moved, err)
	}
	if _, err := q.Consumer("w1").Dequeue(ctx, 100*time.Millisecond); !errors.Is(err, ErrEmpty) {
		t.Fatalf("dequeued a delayed job early: err %v", err)
	}

	if moved, err := q.PromoteDue(ctx, due); err != nil || moved != 1 {
		t.Fatalf("promoted %d jobs at the due time, want 1 (err %v)", moved, err)
	}
	if n, _ := q.Delayed(ctx); n != 0 {
		t.Errorf("delayed set still has %d jobs", n)
	}
	got, err := q.Consumer("w1").Dequeue(ctx, time.Second)
	if err != nil || got != "later" {
		t.Errorf("got %q, %v; want the promoted job", got, err)
	}
}

func TestEnqueueAtPastTimeIsImmediate(t *testing.T) {
	q, _ := newQueue(t)
	ctx := context.Background()
	if err := q.EnqueueAt(ctx, "now", time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if n, _ := q.Len(ctx); n != 1 {
		t.Errorf("pending has %d jobs, want 1", n)
	}
	if n, _ := q.Delayed(ctx); n != 0 {
		t.Errorf("delayed set has %d jobs, want 0", n)
	}
}

func TestPromoteDueMovesEachJobOnce(t *testing.T) {
	q, _ := newQueue(t)
	ctx := context.Background()
	due := time.Now().Add(time.Hour)
	for _, id := range []string{"a", "b", "c"} {
		if err := q.EnqueueAt(ctx, id, due); err != nil {
			t.Fatal(err)
		}
	}

	// Several workers promote at the same time; each job must land on
	// the pending list exactly once.
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = q.PromoteDue(ctx, due)
		}()
	}
	wg.Wait()
	if n, _ := q.Len(ctx); n != 3 {
		t.Errorf("pending has %d jobs, want 3", n)
	}
}
