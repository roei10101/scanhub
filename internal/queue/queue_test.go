package queue

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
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
