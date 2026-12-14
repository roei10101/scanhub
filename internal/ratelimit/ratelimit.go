// Package ratelimit implements fixed-window rate limits stored in Redis,
// so every API instance enforces the same budget.
package ratelimit

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// Rule is a budget of Limit requests per Window.
type Rule struct {
	Limit  int64
	Window time.Duration
}

// Result describes the outcome of one Allow call.
type Result struct {
	Allowed bool
	// Remaining is how many requests are left in the current window.
	Remaining int64
	// RetryAfter is how long until the window resets. It is only
	// meaningful when the request was refused.
	RetryAfter time.Duration
}

// Limiter counts requests per key in Redis.
type Limiter struct {
	rdb    redis.Scripter
	prefix string
}

// New returns a limiter that stores its counters under prefix.
func New(rdb redis.Scripter, prefix string) *Limiter {
	return &Limiter{rdb: rdb, prefix: prefix}
}

// incr bumps the counter and starts the window on the first hit, in one
// round trip. Doing INCR and PEXPIRE separately could leave a counter
// without a TTL if the process died in between, locking the key forever.
var incr = redis.NewScript(`
local n = redis.call("INCR", KEYS[1])
if n == 1 then
  redis.call("PEXPIRE", KEYS[1], ARGV[1])
end
return {n, redis.call("PTTL", KEYS[1])}
`)

// Allow records one request for key under rule and reports whether it
// fits in the budget.
func (l *Limiter) Allow(ctx context.Context, name, key string, rule Rule) (Result, error) {
	k := fmt.Sprintf("%s:%s:%s", l.prefix, name, key)
	vals, err := incr.Run(ctx, l.rdb, []string{k}, rule.Window.Milliseconds()).Int64Slice()
	if err != nil {
		return Result{}, fmt.Errorf("rate limit %s: %w", name, err)
	}
	n, ttl := vals[0], time.Duration(vals[1])*time.Millisecond
	if ttl < 0 {
		ttl = rule.Window
	}
	if n > rule.Limit {
		return Result{Allowed: false, RetryAfter: ttl}, nil
	}
	return Result{Allowed: true, Remaining: rule.Limit - n}, nil
}
