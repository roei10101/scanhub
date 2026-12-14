package metrics

import (
	"context"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// QueueStats reports how many jobs are waiting in the queue.
type QueueStats interface {
	Len(ctx context.Context) (int64, error)
	Delayed(ctx context.Context) (int64, error)
}

// queueTimeout bounds the Redis calls one scrape makes, so a slow Redis
// shows up as missing samples instead of a hung scrape.
const queueTimeout = 2 * time.Second

var (
	pendingDesc = prometheus.NewDesc(namespace+"_queue_pending_jobs",
		"Jobs waiting to be picked up by a worker.", nil, nil)
	delayedDesc = prometheus.NewDesc(namespace+"_queue_delayed_jobs",
		"Retries waiting for their backoff to elapse.", nil, nil)
)

// queueCollector reads the queue depth at scrape time rather than
// tracking it in a gauge: the queue is shared by every process, and
// only Redis knows the current value.
type queueCollector struct{ q QueueStats }

func (c queueCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- pendingDesc
	ch <- delayedDesc
}

func (c queueCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), queueTimeout)
	defer cancel()
	if n, err := c.q.Len(ctx); err == nil {
		ch <- prometheus.MustNewConstMetric(pendingDesc, prometheus.GaugeValue, float64(n))
	} else {
		ch <- prometheus.NewInvalidMetric(pendingDesc, err)
	}
	if n, err := c.q.Delayed(ctx); err == nil {
		ch <- prometheus.MustNewConstMetric(delayedDesc, prometheus.GaugeValue, float64(n))
	} else {
		ch <- prometheus.NewInvalidMetric(delayedDesc, err)
	}
}

// WatchQueue exports the depth of q, read on every scrape.
func (m *Metrics) WatchQueue(q QueueStats) {
	m.reg.MustRegister(queueCollector{q: q})
}
