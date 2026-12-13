package main

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/roei10101/scanhub/internal/config"
	"github.com/roei10101/scanhub/internal/db"
)

// queuePrefix namespaces every Redis key the service uses.
const queuePrefix = "scanhub:scans"

func openPostgres(ctx context.Context, cfg config.Config) (*pgxpool.Pool, error) {
	return db.Open(ctx, cfg.DatabaseURL)
}

func openRedis(ctx context.Context, cfg config.Config) (*redis.Client, error) {
	opts, err := redis.ParseURL(cfg.RedisURL)
	if err != nil {
		return nil, fmt.Errorf("parse redis url: %w", err)
	}
	rdb := redis.NewClient(opts)
	if err := rdb.Ping(ctx).Err(); err != nil {
		_ = rdb.Close()
		return nil, fmt.Errorf("connect to redis: %w", err)
	}
	return rdb, nil
}

func migrate(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	pool, err := openPostgres(ctx, cfg)
	if err != nil {
		return err
	}
	defer pool.Close()
	applied, err := db.Migrate(ctx, pool)
	if err != nil {
		return err
	}
	log.Info("migrations applied", "count", len(applied), "files", applied)
	return nil
}
