package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/roei10101/scanhub/internal/metrics"
)

// startMetrics serves /metrics on addr and exports the depth of q. The
// returned stop function shuts the listener down. With an empty addr
// metrics are off: it returns a nil *Metrics, which records nothing,
// and a no-op stop.
//
// The listener is opened before returning so a bad or taken address
// fails startup instead of being discovered when a scrape times out.
func startMetrics(ctx context.Context, addr string, q metrics.QueueStats, log *slog.Logger) (*metrics.Metrics, func(context.Context), error) {
	if addr == "" {
		return nil, func(context.Context) {}, nil
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return nil, nil, fmt.Errorf("metrics listener: %w", err)
	}
	m := metrics.New()
	m.WatchQueue(q)

	mux := http.NewServeMux()
	mux.Handle("GET /metrics", m.Handler())
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      10 * time.Second,
	}
	go func() {
		log.Info("serving metrics", "addr", ln.Addr().String())
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("metrics listener stopped", "err", err)
		}
	}()
	return m, func(ctx context.Context) { _ = srv.Shutdown(ctx) }, nil
}
