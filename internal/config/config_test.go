package config

import (
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := load(env(map[string]string{
		"SCANHUB_DATABASE_URL": "postgres://localhost/scanhub",
		"SCANHUB_JWT_SECRET":   strings.Repeat("x", 32),
	}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.HTTPAddr != ":8080" || cfg.TokenTTL != 15*time.Minute || cfg.RefreshTTL != 30*24*time.Hour || cfg.WorkerConcurrency != 4 ||
		cfg.RetryBaseDelay != 5*time.Second || cfg.RetryMaxDelay != 2*time.Minute {
		t.Errorf("unexpected defaults: %+v", cfg)
	}
}

func TestLoadReportsEveryProblem(t *testing.T) {
	_, err := load(env(map[string]string{
		"SCANHUB_JWT_SECRET":         "short",
		"SCANHUB_SCAN_TIMEOUT":       "soon",
		"SCANHUB_WORKER_CONCURRENCY": "-1",
	}))
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, want := range []string{"SCANHUB_DATABASE_URL", "SCANHUB_JWT_SECRET", "SCANHUB_SCAN_TIMEOUT", "SCANHUB_WORKER_CONCURRENCY"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not mention %s: %v", want, err)
		}
	}
}

func TestLoadRejectsRetryMaxBelowBase(t *testing.T) {
	_, err := load(env(map[string]string{
		"SCANHUB_DATABASE_URL":     "postgres://localhost/scanhub",
		"SCANHUB_JWT_SECRET":       strings.Repeat("x", 32),
		"SCANHUB_RETRY_BASE_DELAY": "1m",
		"SCANHUB_RETRY_MAX_DELAY":  "10s",
	}))
	if err == nil || !strings.Contains(err.Error(), "SCANHUB_RETRY_MAX_DELAY") {
		t.Errorf("got %v, want an error about the retry delays", err)
	}
}

func TestLoadRateBudgets(t *testing.T) {
	cfg, err := load(env(map[string]string{
		"SCANHUB_DATABASE_URL": "postgres://localhost/scanhub",
		"SCANHUB_JWT_SECRET":   strings.Repeat("x", 32),
		"SCANHUB_RATE_AUTH":    "5/30s",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AuthRate.Limit != 5 || cfg.AuthRate.Window != 30*time.Second {
		t.Errorf("AuthRate = %+v, want 5 per 30s", cfg.AuthRate)
	}
	if cfg.ScanRate.Limit != 60 || cfg.ScanRate.Window != time.Hour {
		t.Errorf("ScanRate = %+v, want the default of 60 per hour", cfg.ScanRate)
	}
}

func TestParseRateRejectsMalformedBudgets(t *testing.T) {
	for _, v := range []string{"10", "0/1m", "-3/1m", "ten/1m", "10/soon", "10/10ms"} {
		if _, err := parseRate(v); err == nil {
			t.Errorf("parseRate(%q) succeeded", v)
		}
	}
}

func TestLoadRetention(t *testing.T) {
	base := map[string]string{
		"SCANHUB_DATABASE_URL": "postgres://localhost/scanhub",
		"SCANHUB_JWT_SECRET":   strings.Repeat("x", 32),
	}
	for v, want := range map[string]time.Duration{"": 0, "0": 0, "168h": 7 * 24 * time.Hour} {
		base["SCANHUB_RETENTION"] = v
		cfg, err := load(env(base))
		if err != nil {
			t.Fatalf("%q: %v", v, err)
		}
		if cfg.Retention != want {
			t.Errorf("SCANHUB_RETENTION=%q gave %s, want %s", v, cfg.Retention, want)
		}
	}
	base["SCANHUB_RETENTION"] = "a week"
	if _, err := load(env(base)); err == nil {
		t.Error("a malformed retention was accepted")
	}
}

func TestLoadMetricsAddr(t *testing.T) {
	base := map[string]string{
		"SCANHUB_DATABASE_URL": "postgres://localhost/scanhub",
		"SCANHUB_JWT_SECRET":   strings.Repeat("x", 32),
	}
	cfg, err := load(env(base))
	if err != nil || cfg.MetricsAddr != "" {
		t.Fatalf("metrics should be off by default: addr=%q err=%v", cfg.MetricsAddr, err)
	}

	base["SCANHUB_METRICS_ADDR"] = "127.0.0.1:9090"
	if cfg, err = load(env(base)); err != nil || cfg.MetricsAddr != "127.0.0.1:9090" {
		t.Errorf("addr=%q err=%v", cfg.MetricsAddr, err)
	}

	base["SCANHUB_METRICS_ADDR"] = ":8080"
	if _, err := load(env(base)); err == nil || !strings.Contains(err.Error(), "SCANHUB_METRICS_ADDR") {
		t.Errorf("metrics on the API port was accepted: %v", err)
	}
}

func TestLoadRefreshTTLZeroTurnsRefreshTokensOff(t *testing.T) {
	cfg, err := load(env(map[string]string{
		"SCANHUB_DATABASE_URL": "postgres://localhost/scanhub",
		"SCANHUB_JWT_SECRET":   strings.Repeat("x", 32),
		"SCANHUB_REFRESH_TTL":  "0",
	}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.RefreshTTL != 0 {
		t.Errorf("RefreshTTL = %s, want 0", cfg.RefreshTTL)
	}
}

func TestLoadCallbackSettings(t *testing.T) {
	base := map[string]string{
		"SCANHUB_DATABASE_URL": "postgres://localhost/scanhub",
		"SCANHUB_JWT_SECRET":   strings.Repeat("x", 32),
	}
	with := func(extra map[string]string) map[string]string {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}

	cfg, err := load(env(base))
	if err != nil || len(cfg.CallbackSecret) != 0 || cfg.CallbackAllowPrivate {
		t.Errorf("callbacks should default to off: %+v, %v", cfg, err)
	}

	cfg, err = load(env(with(map[string]string{
		"SCANHUB_CALLBACK_SECRET":        strings.Repeat("s", 32),
		"SCANHUB_CALLBACK_ALLOW_PRIVATE": "true",
	})))
	if err != nil || string(cfg.CallbackSecret) != strings.Repeat("s", 32) || !cfg.CallbackAllowPrivate {
		t.Errorf("got %+v, %v", cfg, err)
	}

	cfg, err = load(env(with(map[string]string{
		"SCANHUB_CALLBACK_SECRET":          strings.Repeat("n", 32),
		"SCANHUB_CALLBACK_SECRET_PREVIOUS": strings.Repeat("o", 32),
	})))
	if err != nil || string(cfg.CallbackSecretPrevious) != strings.Repeat("o", 32) {
		t.Errorf("previous secret: got %+v, %v", cfg, err)
	}

	for name, extra := range map[string]map[string]string{
		"without a current secret": {"SCANHUB_CALLBACK_SECRET_PREVIOUS": strings.Repeat("o", 32)},
		"too short": {
			"SCANHUB_CALLBACK_SECRET":          strings.Repeat("n", 32),
			"SCANHUB_CALLBACK_SECRET_PREVIOUS": "short",
		},
		"same as current": {
			"SCANHUB_CALLBACK_SECRET":          strings.Repeat("n", 32),
			"SCANHUB_CALLBACK_SECRET_PREVIOUS": strings.Repeat("n", 32),
		},
	} {
		if _, err := load(env(with(extra))); err == nil || !strings.Contains(err.Error(), "SCANHUB_CALLBACK_SECRET_PREVIOUS") {
			t.Errorf("previous secret %s: got %v, want an error naming it", name, err)
		}
	}

	for key, val := range map[string]string{
		"SCANHUB_CALLBACK_SECRET":        "too short",
		"SCANHUB_CALLBACK_ALLOW_PRIVATE": "sometimes",
	} {
		if _, err := load(env(with(map[string]string{key: val}))); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%s=%q: got %v, want an error naming it", key, val, err)
		}
	}
}
