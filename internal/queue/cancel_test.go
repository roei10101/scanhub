package queue

import (
	"context"
	"testing"
	"time"
)

func TestPublishCancelReachesListeners(t *testing.T) {
	q, _ := newQueue(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Two workers: a cancel goes to all of them, since the API does not
	// know which one holds the job.
	got := make(chan string, 4)
	for range 2 {
		l, err := q.ListenCancels(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		go l.Run(ctx, func(id string) { got <- id })
	}

	if err := q.PublishCancel(ctx, "job-1"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case id := <-got:
			if id != "job-1" {
				t.Errorf("got %q, want job-1", id)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("cancel was not delivered to every listener")
		}
	}
}

func TestCancelChannelIsScopedToPrefix(t *testing.T) {
	q, _ := newQueue(t)
	other, _ := newQueue(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	l, err := q.ListenCancels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	got := make(chan string, 1)
	go l.Run(ctx, func(id string) { got <- id })

	if err := other.PublishCancel(ctx, "elsewhere"); err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-got:
		t.Fatalf("received %q from another queue", id)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestCancelListenerRunStopsOnClose(t *testing.T) {
	q, _ := newQueue(t)
	l, err := q.ListenCancels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		l.Run(context.Background(), func(string) {})
		close(done)
	}()
	_ = l.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run kept going after Close")
	}
}
