package api

import (
	"context"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	apispec "github.com/roei10101/scanhub/api"
	"github.com/roei10101/scanhub/internal/auth"
	"github.com/roei10101/scanhub/internal/metrics"
	"github.com/roei10101/scanhub/internal/ratelimit"
	"github.com/roei10101/scanhub/internal/scanner"
	"github.com/roei10101/scanhub/internal/store"
)

// Enqueuer hands a scan ID to the workers.
type Enqueuer interface {
	Enqueue(ctx context.Context, id string) error
}

// CancelPublisher tells the workers that a scan was canceled, so the
// one running it can stop the scanner.
type CancelPublisher interface {
	PublishCancel(ctx context.Context, id string) error
}

// CallbackPolicy controls the callback_url field of new scans. The
// worker sends the callbacks; the API only accepts and checks the URLs.
type CallbackPolicy struct {
	// Enabled accepts callback URLs. Without it a scan that names one is
	// rejected rather than silently never notified.
	Enabled bool
	// AllowPrivate accepts http and private or loopback hosts, for local
	// development only.
	AllowPrivate bool
}

// Server holds the dependencies of the HTTP handlers.
type Server struct {
	Store *store.Store
	Queue Enqueuer
	// Cancels notifies workers of canceled scans. Nil means a running
	// scan finishes its attempt before the cancel takes effect.
	Cancels CancelPublisher
	Tokens  *auth.Tokens
	// RefreshTTL is the lifetime of refresh tokens. Zero turns refresh
	// tokens off: login returns only an access token.
	RefreshTTL    time.Duration
	Runners       scanner.Registry
	MaxInputBytes int64
	Log           *slog.Logger
	// Limiter enforces AuthRate and ScanRate. Nil disables rate limits.
	Limiter  Limiter
	AuthRate ratelimit.Rule
	ScanRate ratelimit.Rule
	// ClientIPHeader is a header from a trusted proxy that holds the
	// caller's address. Empty means use the TCP peer address.
	ClientIPHeader string
	// Metrics records request durations. Nil turns that off.
	Metrics *metrics.Metrics
	// Callbacks decides whether scans may carry a callback_url.
	Callbacks CallbackPolicy
	// Draining is closed when the server starts to shut down. Requests
	// waiting for a scan then answer at once instead of holding up the
	// shutdown. Nil means they always wait their full time.
	Draining <-chan struct{}
	// Ready reports whether downstream dependencies are reachable.
	Ready func(ctx context.Context) error

	waiting atomic.Int64
}

// Handler returns the API with all middleware applied.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /readyz", s.readyz)
	mux.HandleFunc("GET /openapi.yaml", openAPISpec)
	mux.HandleFunc("GET /docs", docs)
	mux.HandleFunc("GET /{$}", root)
	mux.HandleFunc("POST /v1/auth/register", s.limit("register", s.AuthRate, s.clientIP, s.register))
	mux.HandleFunc("POST /v1/auth/login", s.limit("login", s.AuthRate, s.clientIP, s.login))
	mux.HandleFunc("POST /v1/auth/refresh", s.limit("refresh", s.AuthRate, s.clientIP, s.refresh))
	mux.HandleFunc("POST /v1/auth/logout", s.limit("logout", s.AuthRate, s.clientIP, s.logout))
	// Counted per account: guessing the current password with a stolen
	// access token should not get easier by switching addresses.
	mux.HandleFunc("POST /v1/auth/password", s.requireLogin(s.limit("password", s.AuthRate, s.byUser, s.changePassword)))
	// The same budget for everything that checks the password, or guesses
	// could be split between them.
	mux.HandleFunc("POST /v1/auth/delete-account", s.requireLogin(s.limit("password", s.AuthRate, s.byUser, s.deleteAccount)))
	mux.HandleFunc("POST /v1/api-keys", s.requireLogin(s.limit("password", s.AuthRate, s.byUser, s.createAPIKey)))
	mux.HandleFunc("GET /v1/api-keys", s.requireLogin(s.listAPIKeys))
	mux.HandleFunc("DELETE /v1/api-keys/{id}", s.requireLogin(s.deleteAPIKey))
	mux.HandleFunc("POST /v1/scans", s.requireAuth(s.limit("scans", s.ScanRate, s.byUser, s.createScan)))
	mux.HandleFunc("GET /v1/scans", s.requireAuth(s.listScans))
	mux.HandleFunc("GET /v1/scans/{id}", s.requireAuth(s.getScan))
	mux.HandleFunc("DELETE /v1/scans/{id}", s.requireAuth(s.deleteScan))
	mux.HandleFunc("POST /v1/scans/{id}/cancel", s.requireAuth(s.cancelScan))
	// Every call makes a worker send requests to a host the client chose.
	mux.HandleFunc("POST /v1/scans/{id}/redeliver", s.requireAuth(s.limit("redeliver", s.ScanRate, s.byUser, s.redeliverCallback)))

	var h http.Handler = mux
	h = securityHeaders(h)
	h = recoverPanics(s.Log, h)
	h = observeRequests(s.Metrics, h)
	h = logRequests(s.Log, h)
	h = requestID(h)
	return h
}

// healthz answers as long as the process can serve HTTP. Orchestrators
// use it to decide whether to restart the container.
func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// readyz also checks Postgres and Redis. Failing it takes the instance
// out of the load balancer without restarting it.
func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if s.Ready != nil {
		if err := s.Ready(ctx); err != nil {
			s.Log.Warn("readiness check failed", "err", err)
			writeError(w, http.StatusServiceUnavailable, "a dependency is unavailable")
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func openAPISpec(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/yaml")
	_, _ = w.Write(apispec.OpenAPI)
}
