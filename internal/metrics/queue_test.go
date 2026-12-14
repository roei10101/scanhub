package metrics

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type fakeQueue struct {
	pending, delayed int64
	err              error
}

func (f fakeQueue) Len(context.Context) (int64, error)     { return f.pending, f.err }
func (f fakeQueue) Delayed(context.Context) (int64, error) { return f.delayed, f.err }

func TestWatchQueueReportsDepth(t *testing.T) {
	m := New()
	m.WatchQueue(fakeQueue{pending: 7, delayed: 3})
	out := scrape(t, m)
	for _, want := range []string{"scanhub_queue_pending_jobs 7", "scanhub_queue_delayed_jobs 3"} {
		if !strings.Contains(out, want) {
			t.Errorf("scrape is missing %q", want)
		}
	}
}

func TestWatchQueueDropsDepthWhenRedisIsDown(t *testing.T) {
	m := New()
	m.WatchQueue(fakeQueue{err: errors.New("connection refused")})
	out := scrape(t, m)
	// A zero would look like an idle queue, so the sample goes missing
	// instead; everything else is still served.
	if strings.Contains(out, "scanhub_queue_pending_jobs") {
		t.Error("queue depth exported although it could not be read")
	}
	if !strings.Contains(out, "go_goroutines") {
		t.Error("a failing queue collector hid the other metrics")
	}
}
