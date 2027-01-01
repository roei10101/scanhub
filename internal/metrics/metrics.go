// Package metrics defines the Prometheus metrics scanhub exports and
// the HTTP handler that serves them.
//
// Every recording method is safe to call on a nil *Metrics, so code
// that runs with metrics turned off (and most tests) needs no checks.
package metrics

import (
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const namespace = "scanhub"

// Scan outcomes used as the outcome label.
const (
	OutcomeSucceeded = "succeeded"
	OutcomeFailed    = "failed"
)

// Metrics holds the collectors of one process.
type Metrics struct {
	reg *prometheus.Registry

	httpDuration  *prometheus.HistogramVec
	scansFinished *prometheus.CounterVec
	scanDuration  *prometheus.HistogramVec
	scanRetries   *prometheus.CounterVec
	recovered     prometheus.Counter
	callbacks     *prometheus.CounterVec
}

// New returns a fresh set of collectors on their own registry, together
// with the Go runtime and process collectors.
func New() *Metrics {
	m := &Metrics{
		reg: prometheus.NewRegistry(),
		httpDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "http_request_duration_seconds",
			Help:      "Time to serve an API request, by route pattern and status code.",
			Buckets:   prometheus.DefBuckets,
		}, []string{"route", "code"}),
		scansFinished: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "scans_finished_total",
			Help:      "Scans that reached a final state, by kind and outcome.",
		}, []string{"kind", "outcome"}),
		scanDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: namespace,
			Name:      "scan_duration_seconds",
			Help:      "Run time of a single scan attempt, by kind.",
			// Scans run external tools: from well under a second up to
			// the scan timeout, which defaults to two minutes.
			Buckets: []float64{0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300},
		}, []string{"kind"}),
		scanRetries: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "scan_retries_total",
			Help:      "Scan attempts that failed with a transient error and were scheduled again.",
		}, []string{"kind"}),
		recovered: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "recovered_jobs_total",
			Help:      "Jobs taken back from workers whose heartbeat expired.",
		}),
		callbacks: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: namespace,
			Name:      "callbacks_total",
			Help:      "Scan callbacks by outcome: delivered, postponed for a later try, or failed for good.",
		}, []string{"outcome"}),
	}
	m.reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		m.httpDuration, m.scansFinished, m.scanDuration, m.scanRetries, m.recovered,
		m.callbacks,
	)
	return m
}

// Handler serves the metrics in the Prometheus text format. A collector
// that fails (Redis down, say) drops its own samples but does not take
// the rest of the scrape with it.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.reg, promhttp.HandlerOpts{ErrorHandling: promhttp.ContinueOnError})
}

// ObserveRequest records one served HTTP request.
func (m *Metrics) ObserveRequest(route string, code int, d time.Duration) {
	if m == nil {
		return
	}
	m.httpDuration.WithLabelValues(route, strconv.Itoa(code)).Observe(d.Seconds())
}

// ObserveAttempt records the run time of one scan attempt.
func (m *Metrics) ObserveAttempt(kind string, d time.Duration) {
	if m == nil {
		return
	}
	m.scanDuration.WithLabelValues(kind).Observe(d.Seconds())
}

// ScanFinished counts a scan that reached a final state.
func (m *Metrics) ScanFinished(kind, outcome string) {
	if m == nil {
		return
	}
	m.scansFinished.WithLabelValues(kind, outcome).Inc()
}

// ScanRetried counts an attempt that will be run again.
func (m *Metrics) ScanRetried(kind string) {
	if m == nil {
		return
	}
	m.scanRetries.WithLabelValues(kind).Inc()
}

// JobsRecovered counts jobs returned to the queue from dead workers.
func (m *Metrics) JobsRecovered(n int) {
	if m == nil || n <= 0 {
		return
	}
	m.recovered.Add(float64(n))
}

// Outcomes of a callback for CallbackSent. A callback can be postponed
// several times, but is delivered or fails only once.
const (
	CallbackDelivered = "delivered"
	CallbackPostponed = "postponed"
	CallbackFailed    = "failed"
)

// CallbackSent counts one try to deliver a callback.
func (m *Metrics) CallbackSent(outcome string) {
	if m == nil {
		return
	}
	m.callbacks.WithLabelValues(outcome).Inc()
}
