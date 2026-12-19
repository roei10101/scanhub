// Package config loads service configuration from environment variables.
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/roei10101/scanhub/internal/ratelimit"
)

// Config holds every setting the API server and the worker need.
type Config struct {
	// HTTPAddr is the address the API server listens on.
	HTTPAddr string
	// MetricsAddr is where Prometheus metrics are served. Keep it off the
	// public network; empty turns the listener off.
	MetricsAddr string
	// DatabaseURL is a PostgreSQL connection string.
	DatabaseURL string
	// RedisURL is a Redis connection URL (redis://host:port/db).
	RedisURL string
	// JWTSecret signs access tokens. It must be at least 32 bytes.
	JWTSecret []byte
	// TokenTTL is how long an issued access token stays valid. Access
	// tokens cannot be revoked, so keep it short.
	TokenTTL time.Duration
	// RefreshTTL is how long a refresh token stays valid if it is not
	// used. Every refresh issues a new one with a fresh lifetime.
	RefreshTTL time.Duration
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
	// AuthRate limits register and login calls per client IP.
	AuthRate ratelimit.Rule
	// ScanRate limits scan submissions per user.
	ScanRate ratelimit.Rule
	// Retention is how long finished scans are kept. Zero keeps them
	// forever.
	Retention time.Duration
	// ClientIPHeader names a header set by a trusted reverse proxy that
	// carries the caller's address. Empty means use the TCP peer address.
	ClientIPHeader string
	// CallbackSecret signs scan callbacks. Empty turns callbacks off,
	// and the API then rejects scans that ask for one.
	CallbackSecret []byte
	// CallbackSecretPrevious, while a rotation rolls out, adds a second
	// signature with the old secret to every callback.
	CallbackSecretPrevious []byte
	// CallbackAllowPrivate lets callbacks use http and reach loopback
	// and private addresses. For local development only.
	CallbackAllowPrivate bool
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
	// durOrOff is dur that also accepts "0" for "turned off".
	durOrOff := func(key string, def time.Duration) time.Duration {
		if getenv(key) == "0" {
			return 0
		}
		return dur(key, def)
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

	boolean := func(key string) bool {
		v := getenv(key)
		if v == "" {
			return false
		}
		b, err := strconv.ParseBool(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: want true or false, got %q", key, v))
		}
		return b
	}

	rate := func(key string, def ratelimit.Rule) ratelimit.Rule {
		v := getenv(key)
		if v == "" {
			return def
		}
		r, err := parseRate(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", key, err))
			return def
		}
		return r
	}

	cfg := Config{
		HTTPAddr:          str("SCANHUB_HTTP_ADDR", ":8080"),
		MetricsAddr:       getenv("SCANHUB_METRICS_ADDR"),
		DatabaseURL:       getenv("SCANHUB_DATABASE_URL"),
		RedisURL:          str("SCANHUB_REDIS_URL", "redis://localhost:6379/0"),
		JWTSecret:         []byte(getenv("SCANHUB_JWT_SECRET")),
		TokenTTL:          dur("SCANHUB_TOKEN_TTL", 15*time.Minute),
		RefreshTTL:        durOrOff("SCANHUB_REFRESH_TTL", 30*24*time.Hour),
		ScanTimeout:       dur("SCANHUB_SCAN_TIMEOUT", 2*time.Minute),
		RetryBaseDelay:    dur("SCANHUB_RETRY_BASE_DELAY", 5*time.Second),
		RetryMaxDelay:     dur("SCANHUB_RETRY_MAX_DELAY", 2*time.Minute),
		WorkerConcurrency: int(num("SCANHUB_WORKER_CONCURRENCY", 4)),
		MaxInputBytes:     num("SCANHUB_MAX_INPUT_BYTES", 1<<20),
		ToolsentryBin:     str("SCANHUB_TOOLSENTRY_BIN", "toolsentry"),
		InjectevalBin:     str("SCANHUB_INJECTEVAL_BIN", "injecteval"),
		AuthRate:          rate("SCANHUB_RATE_AUTH", ratelimit.Rule{Limit: 10, Window: time.Minute}),
		ScanRate:          rate("SCANHUB_RATE_SCANS", ratelimit.Rule{Limit: 60, Window: time.Hour}),
		ClientIPHeader:    getenv("SCANHUB_CLIENT_IP_HEADER"),
		CallbackSecret:    []byte(getenv("SCANHUB_CALLBACK_SECRET")),

		CallbackSecretPrevious: []byte(getenv("SCANHUB_CALLBACK_SECRET_PREVIOUS")),
		CallbackAllowPrivate:   boolean("SCANHUB_CALLBACK_ALLOW_PRIVATE"),
	}
	if v := getenv("SCANHUB_RETENTION"); v != "" && v != "0" {
		cfg.Retention = dur("SCANHUB_RETENTION", 0)
	}
	if cfg.DatabaseURL == "" {
		errs = append(errs, errors.New("SCANHUB_DATABASE_URL is required"))
	}
	if len(cfg.JWTSecret) < minSecretLen {
		errs = append(errs, fmt.Errorf("SCANHUB_JWT_SECRET must be at least %d bytes", minSecretLen))
	}
	if n := len(cfg.CallbackSecret); n > 0 && n < minSecretLen {
		errs = append(errs, fmt.Errorf("SCANHUB_CALLBACK_SECRET must be at least %d bytes", minSecretLen))
	}
	if prev := cfg.CallbackSecretPrevious; len(prev) > 0 {
		switch {
		case len(cfg.CallbackSecret) == 0:
			errs = append(errs, errors.New("SCANHUB_CALLBACK_SECRET_PREVIOUS needs SCANHUB_CALLBACK_SECRET"))
		case len(prev) < minSecretLen:
			errs = append(errs, fmt.Errorf("SCANHUB_CALLBACK_SECRET_PREVIOUS must be at least %d bytes", minSecretLen))
		case string(prev) == string(cfg.CallbackSecret):
			errs = append(errs, errors.New("SCANHUB_CALLBACK_SECRET_PREVIOUS must differ from SCANHUB_CALLBACK_SECRET"))
		}
	}
	if cfg.MetricsAddr != "" && cfg.MetricsAddr == cfg.HTTPAddr {
		// Sharing the port would publish the metrics on the API.
		errs = append(errs, fmt.Errorf("SCANHUB_METRICS_ADDR must differ from SCANHUB_HTTP_ADDR (%s)", cfg.HTTPAddr))
	}
	if cfg.RetryMaxDelay < cfg.RetryBaseDelay {
		errs = append(errs, fmt.Errorf("SCANHUB_RETRY_MAX_DELAY (%s) must not be below SCANHUB_RETRY_BASE_DELAY (%s)", cfg.RetryMaxDelay, cfg.RetryBaseDelay))
	}
	return cfg, errors.Join(errs...)
}

// parseRate reads a budget written as "10/1m": ten requests per minute.
func parseRate(v string) (ratelimit.Rule, error) {
	bad := fmt.Errorf("want a budget like 10/1m, got %q", v)
	n, w, ok := strings.Cut(v, "/")
	if !ok {
		return ratelimit.Rule{}, bad
	}
	limit, err := strconv.ParseInt(n, 10, 64)
	if err != nil || limit <= 0 {
		return ratelimit.Rule{}, bad
	}
	window, err := time.ParseDuration(w)
	if err != nil || window < time.Second {
		return ratelimit.Rule{}, bad
	}
	return ratelimit.Rule{Limit: limit, Window: window}, nil
}
