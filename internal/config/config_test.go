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
	if cfg.HTTPAddr != ":8080" || cfg.TokenTTL != time.Hour || cfg.WorkerConcurrency != 4 {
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
