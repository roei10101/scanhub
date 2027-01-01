// Package worker takes scan jobs off the queue and runs them.
package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/roei10101/scanhub/internal/metrics"
	"github.com/roei10101/scanhub/internal/queue"
	"github.com/roei10101/scanhub/internal/scanner"
	"github.com/roei10101/scanhub/internal/store"
)

// MaxAttempts is how many times a scan runs before a retryable error
// becomes final.
const MaxAttempts = 3

// Store is the subset of store.Store the worker needs.
type Store interface {
	ClaimScan(ctx context.Context, id uuid.UUID) (store.Scan, error)
	CompleteScan(ctx context.Context, id uuid.UUID, result json.RawMessage) error
	FailScan(ctx context.Context, id uuid.UUID, msg string) error
	RequeueScan(ctx context.Context, id uuid.UUID) error
	ClaimCallbacks(ctx context.Context, lease time.Duration, limit int) ([]store.Callback, error)
	FinishCallback(ctx context.Context, scanID uuid.UUID) error
	PostponeCallback(ctx context.Context, scanID uuid.UUID, delay time.Duration) error
}

// Consumer is the subset of queue.Consumer the worker needs.
type Consumer interface {
	Dequeue(ctx context.Context, timeout time.Duration) (string, error)
	Ack(ctx context.Context, id string) error
}

// Scheduler puts a job back on the queue for another attempt once the
// given time has come.
type Scheduler interface {
	EnqueueAt(ctx context.Context, id string, at time.Time) error
}

// Worker runs scans.
type Worker struct {
	Store       Store
	Consumer    Consumer
	Queue       Scheduler
	Runners     scanner.Registry
	Concurrency int
	ScanTimeout time.Duration
	Log         *slog.Logger

	// Retry spaces out attempts after a transient failure. The zero
	// value retries immediately.
	Retry Backoff

	// Metrics counts outcomes, retries and attempt durations. Nil turns
	// that off.
	Metrics *metrics.Metrics

	// Notifier sends the callbacks of scans that ask for one. Nil
	// turns callbacks off.
	Notifier Notifier

	// PollTimeout is how long one Dequeue call blocks. Shorter values
	// make shutdown faster at the cost of more Redis round trips.
	PollTimeout time.Duration

	mu        sync.Mutex
	running   map[string]context.CancelCauseFunc
	notifying sync.WaitGroup
}

// errCanceledByUser is the cause attached to an attempt stopped by Cancel.
var errCanceledByUser = errors.New("scan canceled by user")

// Cancel stops the attempt of jobID if this worker is running it and
// reports whether it was. Canceling the attempt's context makes the
// scanner kill its process group. Call it for every cancel request; a
// worker that does not hold the job ignores it.
func (w *Worker) Cancel(jobID string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	stop, ok := w.running[jobID]
	if ok {
		stop(errCanceledByUser)
	}
	return ok
}

// track makes jobID cancelable through Cancel until the returned
// function is called.
func (w *Worker) track(jobID string, stop context.CancelCauseFunc) (untrack func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.running == nil {
		w.running = map[string]context.CancelCauseFunc{}
	}
	w.running[jobID] = stop
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		delete(w.running, jobID)
	}
}

// Run processes jobs until ctx is canceled, then waits for scans that
// are already running to finish and for their callbacks to be sent. It also
// sends the callbacks that a worker which died left behind.
func (w *Worker) Run(ctx context.Context) {
	var wg sync.WaitGroup
	if w.Notifier != nil {
		wg.Go(func() { w.callbackLoop(ctx) })
	}
	for range w.Concurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.loop(ctx)
		}()
	}
	wg.Wait()
	w.WaitCallbacks()
}

func (w *Worker) loop(ctx context.Context) {
	poll := w.PollTimeout
	if poll == 0 {
		poll = 5 * time.Second
	}
	for ctx.Err() == nil {
		id, err := w.Consumer.Dequeue(ctx, poll)
		if errors.Is(err, queue.ErrEmpty) || ctx.Err() != nil {
			continue
		}
		if err != nil {
			w.Log.Error("dequeue failed", "err", err)
			sleep(ctx, time.Second)
			continue
		}
		// The scan itself must not be cut short by shutdown: finishing
		// it is cheaper than redoing it. Its own timeout still applies.
		w.Process(context.WithoutCancel(ctx), id)
	}
}

// Process runs one job end to end and acknowledges it.
func (w *Worker) Process(ctx context.Context, jobID string) {
	log := w.Log.With("scan_id", jobID)
	if err := w.process(ctx, jobID, log); err != nil {
		// Leave the job un-acked: it stays in this consumer's
		// processing list and is recovered later.
		log.Error("processing failed, job kept for recovery", "err", err)
		return
	}
	if err := w.Consumer.Ack(ctx, jobID); err != nil {
		log.Error("ack failed", "err", err)
	}
}

func (w *Worker) process(ctx context.Context, jobID string, log *slog.Logger) error {
	id, err := uuid.Parse(jobID)
	if err != nil {
		log.Warn("dropping malformed job id")
		return nil //nolint:nilerr // acking drops the job, which is what we want
	}
	scan, err := w.Store.ClaimScan(ctx, id)
	if errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrNotFound) {
		// Canceled, deleted, or a duplicate delivery of a scan that
		// already ran. Nothing to do.
		log.Info("skipping job that is no longer queued", "reason", err)
		return nil
	}
	if err != nil {
		return fmt.Errorf("claim: %w", err)
	}
	log = log.With("kind", scan.Kind, "attempt", scan.Attempts)

	runner, ok := w.Runners[string(scan.Kind)]
	if !ok {
		return w.Store.FailScan(ctx, id, fmt.Sprintf("no runner for scan kind %q", scan.Kind))
	}

	start := time.Now()
	attemptCtx, stop := context.WithCancelCause(ctx)
	untrack := w.track(jobID, stop)
	runCtx, cancel := context.WithTimeout(attemptCtx, w.ScanTimeout)
	result, runErr := runner.Run(runCtx, scan.Input)
	cancel()
	untrack()
	canceled := errors.Is(context.Cause(attemptCtx), errCanceledByUser)
	stop(nil)
	elapsed := time.Since(start)
	log = log.With("duration_ms", elapsed.Milliseconds())
	kind := string(scan.Kind)
	w.Metrics.ObserveAttempt(kind, elapsed)

	if canceled {
		// The API marked the row canceled before asking us to stop, so
		// this write is expected to conflict and the job is dropped. It
		// still goes through the store so a stray cancel message cannot
		// leave a scan stuck as running.
		log.Info("scan stopped after a cancel request")
		return dropIfGone(log, w.Store.FailScan(ctx, id, errCanceledByUser.Error()))
	}

	// Outcomes are counted only once they are stored. A failed write
	// leaves the job for recovery, and the scan would be counted twice.
	switch {
	case runErr == nil:
		log.Info("scan succeeded")
		if err := w.Store.CompleteScan(ctx, id, result); err != nil {
			return dropIfGone(log, err)
		}
		w.Metrics.ScanFinished(kind, metrics.OutcomeSucceeded)
		w.sendCallbacks(ctx)
	case scanner.IsPermanent(runErr) || scan.Attempts >= MaxAttempts:
		log.Warn("scan failed", "err", runErr)
		if err := w.Store.FailScan(ctx, id, runErr.Error()); err != nil {
			return dropIfGone(log, err)
		}
		w.Metrics.ScanFinished(kind, metrics.OutcomeFailed)
		w.sendCallbacks(ctx)
	default:
		delay := w.Retry.Delay(scan.Attempts)
		log.Warn("scan attempt failed, retrying", "err", runErr, "retry_in", delay)
		if err := w.Store.RequeueScan(ctx, id); err != nil {
			return dropIfGone(log, fmt.Errorf("requeue: %w", err))
		}
		if err := w.Queue.EnqueueAt(ctx, jobID, time.Now().Add(delay)); err != nil {
			return err
		}
		w.Metrics.ScanRetried(kind)
	}
	return nil
}

// dropIfGone handles a store write that found the scan no longer
// running, because it was canceled or deleted while the attempt ran.
// The row has the final say, so the job is acked and the attempt's
// outcome discarded. Returning the error instead would leave the job on
// this consumer's processing list, where recovery never looks while the
// consumer is alive.
func dropIfGone(log *slog.Logger, err error) error {
	if errors.Is(err, store.ErrConflict) || errors.Is(err, store.ErrNotFound) {
		log.Info("discarding attempt for a scan that is no longer running", "reason", err)
		return nil
	}
	return err
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
