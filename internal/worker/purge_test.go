package worker

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"
)

var discardLog = slog.New(slog.NewTextHandler(io.Discard, nil))

type fakePurger struct {
	mu      sync.Mutex
	cutoffs []time.Time
}

func (p *fakePurger) PurgeFinished(_ context.Context, cutoff time.Time) (int64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cutoffs = append(p.cutoffs, cutoff)
	return 1, nil
}

func TestPurgeRunsAtStartAndOnTick(t *testing.T) {
	p := &fakePurger{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	start := time.Now()
	go func() {
		Purge(ctx, p, 24*time.Hour, 10*time.Millisecond, discardLog)
		close(done)
	}()
	time.Sleep(35 * time.Millisecond)
	cancel()
	<-done

	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.cutoffs) < 2 {
		t.Fatalf("purged %d times, want at start and on later ticks", len(p.cutoffs))
	}
	want := start.Add(-24 * time.Hour)
	if d := p.cutoffs[0].Sub(want); d < 0 || d > time.Second {
		t.Errorf("cutoff %s is not retention before now (%s)", p.cutoffs[0], want)
	}
}
