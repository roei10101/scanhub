package metrics

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func scrape(t *testing.T, m *Metrics) string {
	t.Helper()
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body, _ := io.ReadAll(rec.Body)
	return string(body)
}

func TestRecordedValuesAreExported(t *testing.T) {
	m := New()
	m.ObserveRequest("GET /v1/scans", 200, 20*time.Millisecond)
	m.ObserveAttempt("toolsentry", 3*time.Second)
	m.ScanFinished("toolsentry", OutcomeSucceeded)
	m.ScanFinished("injecteval", OutcomeFailed)
	m.ScanRetried("injecteval")
	m.JobsRecovered(2)
	m.JobsRecovered(0)
	m.CallbackSent(CallbackDelivered)
	m.CallbackSent(CallbackPostponed)
	m.CallbackSent(CallbackFailed)
	m.CallbackSent(CallbackFailed)

	out := scrape(t, m)
	for _, want := range []string{
		`scanhub_http_request_duration_seconds_count{code="200",route="GET /v1/scans"} 1`,
		`scanhub_scan_duration_seconds_count{kind="toolsentry"} 1`,
		`scanhub_scans_finished_total{kind="toolsentry",outcome="succeeded"} 1`,
		`scanhub_scans_finished_total{kind="injecteval",outcome="failed"} 1`,
		`scanhub_scan_retries_total{kind="injecteval"} 1`,
		`scanhub_recovered_jobs_total 2`,
		`scanhub_callbacks_total{outcome="delivered"} 1`,
		`scanhub_callbacks_total{outcome="postponed"} 1`,
		`scanhub_callbacks_total{outcome="failed"} 2`,
		`go_goroutines`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("scrape is missing %q", want)
		}
	}
}

func TestNilMetricsIsANoOp(*testing.T) {
	var m *Metrics
	m.ObserveRequest("GET /", 200, time.Millisecond)
	m.ObserveAttempt("toolsentry", time.Second)
	m.ScanFinished("toolsentry", OutcomeSucceeded)
	m.ScanRetried("toolsentry")
	m.JobsRecovered(1)
	m.CallbackSent(CallbackDelivered)
}
