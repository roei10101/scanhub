package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sync"

	"github.com/google/uuid"

	"github.com/roei10101/scanhub/internal/config"
	"github.com/roei10101/scanhub/internal/queue"
	"github.com/roei10101/scanhub/internal/scanner"
	"github.com/roei10101/scanhub/internal/store"
	"github.com/roei10101/scanhub/internal/webhook"
	"github.com/roei10101/scanhub/internal/worker"
)

func work(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	pool, err := openPostgres(ctx, cfg)
	if err != nil {
		return err
	}
	defer pool.Close()
	rdb, err := openRedis(ctx, cfg)
	if err != nil {
		return err
	}
	defer rdb.Close()

	// A fresh ID per process: a restarted worker must not adopt the
	// processing list of its previous life while that is being recovered.
	host, _ := os.Hostname()
	consumerID := fmt.Sprintf("%s-%s", host, uuid.NewString()[:8])
	log = log.With("consumer", consumerID)

	st := store.New(pool)
	q := queue.New(rdb, queuePrefix)
	consumer := q.Consumer(consumerID)
	m, stopMetrics, err := startMetrics(ctx, cfg.MetricsAddr, q, log)
	if err != nil {
		return err
	}
	// Deferred so the final counts stay scrapeable until the worker
	// has fully stopped.
	defer stopMetrics(context.WithoutCancel(ctx))

	w := &worker.Worker{
		Store:       st,
		Consumer:    consumer,
		Queue:       q,
		Runners:     scanner.NewRegistry(cfg.ToolsentryBin, cfg.InjectevalBin),
		Concurrency: cfg.WorkerConcurrency,
		ScanTimeout: cfg.ScanTimeout,
		Retry:       worker.Backoff{Base: cfg.RetryBaseDelay, Max: cfg.RetryMaxDelay},
		Metrics:     m,
		Log:         log,
	}
	if len(cfg.CallbackSecret) > 0 {
		w.Notifier = &webhook.Sender{
			Secret:         cfg.CallbackSecret,
			PreviousSecret: cfg.CallbackSecretPrevious,
			Client:         webhook.NewClient(cfg.CallbackAllowPrivate),
		}
	}

	// Subscribe before taking jobs so no cancel for a job this worker
	// runs can be published while it is not yet listening.
	cancels, err := q.ListenCancels(ctx)
	if err != nil {
		return fmt.Errorf("subscribe to cancel requests: %w", err)
	}
	defer cancels.Close()

	maintainCtx, stopMaintain := context.WithCancel(context.WithoutCancel(ctx))
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		cancels.Run(maintainCtx, func(jobID string) {
			if w.Cancel(jobID) {
				log.Info("stopping canceled scan", "scan_id", jobID)
			}
		})
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		worker.Maintain(maintainCtx, q, consumer, st, m, log)
	}()
	if cfg.Retention > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			worker.Purge(maintainCtx, st, cfg.Retention, worker.PurgeInterval, log)
		}()
	}

	log.Info("worker started", "concurrency", cfg.WorkerConcurrency)
	w.Run(ctx) // returns after in-flight scans finish
	// Keep heartbeating until the last scan is done, then drop the
	// heartbeat so nothing waits for the TTL to expire.
	stopMaintain()
	wg.Wait()
	if err := consumer.Stop(context.WithoutCancel(ctx)); err != nil {
		log.Warn("could not remove heartbeat", "err", err)
	}
	log.Info("worker stopped")
	return nil
}
