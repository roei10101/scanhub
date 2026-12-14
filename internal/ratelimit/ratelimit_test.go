package ratelimit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func newLimiter(t *testing.T) *Limiter {
	t.Helper()
	url := os.Getenv("SCANHUB_TEST_REDIS_URL")
	if url == "" {
		t.Skip("set SCANHUB_TEST_REDIS_URL to run Redis tests")
	}
	opts, err := redis.ParseURL(url)
	if err != nil {
		t.Fatal(err)
	}
	rdb := redis.NewClient(opts)
	buf := make([]byte, 6)
	_, _ = rand.Read(buf)
	prefix := "test:" + hex.EncodeToString(buf)
	t.Cleanup(func() {
		ctx := context.Background()
		keys, _ := rdb.Keys(ctx, prefix+":*").Result()
		if len(keys) > 0 {
			rdb.Del(ctx, keys...)
		}
		rdb.Close()
	})
	return New(rdb, prefix)
}

func TestAllowWithinBudget(t *testing.T) {
	l := newLimiter(t)
	ctx := context.Background()
	rule := Rule{Limit: 3, Window: time.Minute}

	for i, want := range []int64{2, 1, 0} {
		res, err := l.Allow(ctx, "login", "203.0.113.7", rule)
		if err != nil {
			t.Fatal(err)
		}
		if !res.Allowed || res.Remaining != want {
			t.Errorf("request %d: got %+v, want allowed with %d left", i+1, res, want)
		}
	}
	res, err := l.Allow(ctx, "login", "203.0.113.7", rule)
	if err != nil {
		t.Fatal(err)
	}
	if res.Allowed {
		t.Fatal("fourth request was allowed")
	}
	if res.RetryAfter <= 0 || res.RetryAfter > time.Minute {
		t.Errorf("RetryAfter = %s, want within the window", res.RetryAfter)
	}
}

func TestKeysAndNamesAreIndependent(t *testing.T) {
	l := newLimiter(t)
	ctx := context.Background()
	rule := Rule{Limit: 1, Window: time.Minute}

	for _, c := range []struct{ name, key string }{
		{"login", "a"}, {"login", "b"}, {"register", "a"},
	} {
		res, err := l.Allow(ctx, c.name, c.key, rule)
		if err != nil {
			t.Fatal(err)
		}
		if !res.Allowed {
			t.Errorf("%s/%s was refused by another counter", c.name, c.key)
		}
	}
}

func TestWindowResets(t *testing.T) {
	l := newLimiter(t)
	ctx := context.Background()
	rule := Rule{Limit: 1, Window: 50 * time.Millisecond}

	if res, _ := l.Allow(ctx, "scans", "u1", rule); !res.Allowed {
		t.Fatal("first request refused")
	}
	if res, _ := l.Allow(ctx, "scans", "u1", rule); res.Allowed {
		t.Fatal("second request allowed in the same window")
	}
	time.Sleep(80 * time.Millisecond)
	if res, _ := l.Allow(ctx, "scans", "u1", rule); !res.Allowed {
		t.Fatal("request refused after the window expired")
	}
}
