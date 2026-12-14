package api

import (
	"context"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/roei10101/scanhub/internal/ratelimit"
)

// Limiter decides whether one more request fits in a budget.
type Limiter interface {
	Allow(ctx context.Context, name, key string, rule ratelimit.Rule) (ratelimit.Result, error)
}

// limit refuses a request with 429 once key has used up its budget.
// keyOf returns the identity to count against. If the limiter itself
// fails the request goes through: a Redis outage should not lock every
// user out of the API, and the queue would fail loudly anyway.
func (s *Server) limit(name string, rule ratelimit.Rule, keyOf func(*http.Request) string, next http.HandlerFunc) http.HandlerFunc {
	if s.Limiter == nil {
		return next
	}
	return func(w http.ResponseWriter, r *http.Request) {
		res, err := s.Limiter.Allow(r.Context(), name, keyOf(r), rule)
		if err != nil {
			s.Log.Warn("rate limiter unavailable, allowing request",
				"request_id", requestIDFrom(r.Context()), "limit", name, "err", err)
			next(w, r)
			return
		}
		if !res.Allowed {
			secs := int(math.Ceil(res.RetryAfter.Seconds()))
			w.Header().Set("Retry-After", strconv.Itoa(max(secs, 1)))
			writeError(w, http.StatusTooManyRequests, "rate limit exceeded, retry later")
			return
		}
		next(w, r)
	}
}

// clientIP returns the caller's address. Behind a proxy, the configured
// header is trusted because the API is only reachable through it.
func (s *Server) clientIP(r *http.Request) string {
	if s.ClientIPHeader != "" {
		v := r.Header.Get(s.ClientIPHeader)
		// X-Forwarded-For style lists: the proxy appends the peer it
		// saw, so the left-most entry is the original client.
		v, _, _ = strings.Cut(v, ",")
		if ip := net.ParseIP(strings.TrimSpace(v)); ip != nil {
			return ip.String()
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) byUser(r *http.Request) string {
	return userIDFrom(r.Context()).String()
}
