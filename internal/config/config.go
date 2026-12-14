// Package config loads service configuration from environment variables.
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"
)

// Config holds every setting the API server and the worker need.
type Config struct {
	// HTTPAddr is the address the API server listens on.
	HTTPAddr string
	// DatabaseURL is a PostgreSQL connection string.
	DatabaseURL string
	// RedisURL is a Redis connection URL (redis://host:port/db).
	RedisURL string
	// JWTSecret signs access tokens. It must be at least 32 bytes.
	JWTSecret []byte
	// TokenTTL is how long an issued access token stays valid.
	TokenTTL time.Duration
	// ScanTimeout bounds a single scan run inside the worker.
	ScanTimeout time.Duration
	// RetryBaseDelay and RetryMaxDelay shape the exponential backoff
	// between attempts of a scan that failed with a transient error.
	RetryBaseDelay time.Duration
	RetryMaxDelay  time.Duration
	// WorkerConcurrency is the number of scans a worker runs in parallel.
	WorkerConcurrency int
	// MaxInputBytes caps the size of a scan input accepted by the API.
	MaxInputBytes int64
	// ToolsentryBin and InjectevalBin are the scanner executables.
	ToolsentryBin string
	InjectevalBin string
}

const minSecretLen = 32

// Load reads the configuration from the environment and validates it.
func Load() (Config, error) {
	return load(os.Getenv)
}

func load(getenv func(string) string) (Config, error) {
	var errs []error
	str := func(key, def string) string {
		if v := getenv(key); v != "" {
			return v
		}
		return def
	}
	dur := func(key string, def time.Duration) time.Duration {
		v := getenv(key)
		if v == "" {
			return def
		}
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			errs = append(errs, fmt.Errorf("%s: want a positive duration like 30s, got %q", key, v))
			return def
		}
		return d
	}
	num := func(key string, def int64) int64 {
		v := getenv(key)
		if v == "" {
			return def
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			errs = append(errs, fmt.Errorf("%s: want a positive integer, got %q", key, v))
			return def
		}
		return n
	}

	cfg := Config{
		HTTPAddr:          str("SCANHUB_HTTP_ADDR", ":8080"),
		DatabaseURL:       getenv("SCANHUB_DATABASE_URL"),
		RedisURL:          str("SCANHUB_REDIS_URL", "redis://localhost:6379/0"),
		JWTSecret:         []byte(getenv("SCANHUB_JWT_SECRET")),
		TokenTTL:          dur("SCANHUB_TOKEN_TTL", time.Hour),
		ScanTimeout:       dur("SCANHUB_SCAN_TIMEOUT", 2*time.Minute),
		RetryBaseDelay:    dur("SCANHUB_RETRY_BASE_DELAY", 5*time.Second),
		RetryMaxDelay:     dur("SCANHUB_RETRY_MAX_DELAY", 2*time.Minute),
		WorkerConcurrency: int(num("SCANHUB_WORKER_CONCURRENCY", 4)),
		MaxInputBytes:     num("SCANHUB_MAX_INPUT_BYTES", 1<<20),
		ToolsentryBin:     str("SCANHUB_TOOLSENTRY_BIN", "toolsentry"),
		InjectevalBin:     str("SCANHUB_INJECTEVAL_BIN", "injecteval"),
	}
	if cfg.DatabaseURL == "" {
		errs = append(errs, errors.New("SCANHUB_DATABASE_URL is required"))
	}
	if len(cfg.JWTSecret) < minSecretLen {
		errs = append(errs, fmt.Errorf("SCANHUB_JWT_SECRET must be at least %d bytes", minSecretLen))
	}
	if cfg.RetryMaxDelay < cfg.RetryBaseDelay {
		errs = append(errs, fmt.Errorf("SCANHUB_RETRY_MAX_DELAY (%s) must not be below SCANHUB_RETRY_BASE_DELAY (%s)", cfg.RetryMaxDelay, cfg.RetryBaseDelay))
	}
	return cfg, errors.Join(errs...)
}
