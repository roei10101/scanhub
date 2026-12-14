package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
)

type idleQueue struct{}

func (idleQueue) Len(context.Context) (int64, error)     { return 0, nil }
func (idleQueue) Delayed(context.Context) (int64, error) { return 0, nil }

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func freeAddr(t *testing.T) string {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func TestStartMetricsOff(t *testing.T) {
	m, stop, err := startMetrics(context.Background(), "", idleQueue{}, quiet)
	if err != nil || m != nil {
		t.Fatalf("m=%v err=%v, want metrics off", m, err)
	}
	stop(context.Background())
}

func TestStartMetricsServesScrapes(t *testing.T) {
	ctx := context.Background()
	addr := freeAddr(t)
	m, stop, err := startMetrics(ctx, addr, idleQueue{}, quiet)
	if err != nil || m == nil {
		t.Fatalf("m=%v err=%v", m, err)
	}
	defer stop(ctx)

	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/metrics", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "scanhub_queue_pending_jobs 0") {
		t.Errorf("status %d, body:\n%s", resp.StatusCode, body)
	}
}

func TestStartMetricsFailsOnATakenAddress(t *testing.T) {
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if _, _, err := startMetrics(context.Background(), ln.Addr().String(), idleQueue{}, quiet); err == nil {
		t.Error("a taken address did not fail startup")
	}
}
