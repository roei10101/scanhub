package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/roei10101/scanhub/internal/api"
	"github.com/roei10101/scanhub/internal/auth"
	"github.com/roei10101/scanhub/internal/config"
	"github.com/roei10101/scanhub/internal/queue"
	"github.com/roei10101/scanhub/internal/ratelimit"
	"github.com/roei10101/scanhub/internal/scanner"
	"github.com/roei10101/scanhub/internal/store"
)

const shutdownGrace = 15 * time.Second

func serve(ctx context.Context, cfg config.Config, log *slog.Logger) error {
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

	q := queue.New(rdb, queuePrefix)
	m, stopMetrics, err := startMetrics(ctx, cfg.MetricsAddr, q, log)
	if err != nil {
		return err
	}
	defer stopMetrics(context.WithoutCancel(ctx))

	draining := make(chan struct{})
	srv := &api.Server{
		Store:          store.New(pool),
		Queue:          q,
		Cancels:        q,
		Tokens:         auth.NewTokens(cfg.JWTSecret, cfg.TokenTTL),
		RefreshTTL:     cfg.RefreshTTL,
		Runners:        scanner.NewRegistry(cfg.ToolsentryBin, cfg.InjectevalBin),
		MaxInputBytes:  cfg.MaxInputBytes,
		Limiter:        ratelimit.New(rdb, "scanhub:ratelimit"),
		AuthRate:       cfg.AuthRate,
		ScanRate:       cfg.ScanRate,
		ClientIPHeader: cfg.ClientIPHeader,
		Metrics:        m,
		Log:            log,
		Callbacks: api.CallbackPolicy{
			Enabled:      len(cfg.CallbackSecret) > 0,
			AllowPrivate: cfg.CallbackAllowPrivate,
		},
		Draining: draining,
		Ready: func(ctx context.Context) error {
			if err := pool.Ping(ctx); err != nil {
				return err
			}
			return rdb.Ping(ctx).Err()
		},
	}

	httpSrv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		// Has to leave room for api.MaxWait plus sending the scan.
		WriteTimeout:   api.MaxWait + 10*time.Second,
		IdleTimeout:    2 * time.Minute,
		MaxHeaderBytes: 16 << 10,
	}
	httpSrv.RegisterOnShutdown(func() { close(draining) })

	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.HTTPAddr)
		errc <- httpSrv.ListenAndServe()
	}()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownGrace)
	defer cancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
