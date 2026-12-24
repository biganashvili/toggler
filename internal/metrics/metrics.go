// Package metrics holds the server's Prometheus metrics (SPEC §8) and serves
// them at /metrics.
//
// Each server has its own registry, so test servers in one process don't
// share counts. Every recording method is safe on a nil *Metrics, which
// records nothing: packages take one optionally.
package metrics

import (
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics are one server's metrics.
type Metrics struct {
	registry         *prometheus.Registry
	sdkRequests      *prometheus.CounterVec
	sseConnections   prometheus.Gauge
	snapshotReload   prometheus.Histogram
	changeRequests   *prometheus.CounterVec
	webhookFailures  prometheus.Counter
	notifyReconnects prometheus.Counter
}

// New returns the server's metrics, with the Go runtime's and the process's
// standard ones alongside.
func New() *Metrics {
	m := &Metrics{
		registry: prometheus.NewRegistry(),
		sdkRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ff_sdk_requests_total",
			Help: "Requests to /sdk/v1 and /ofrep/v1, by endpoint (the route) and HTTP status.",
		}, []string{"endpoint", "status"}),
		sseConnections: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "ff_sse_connections",
			Help: "Open /sdk/v1/stream connections.",
		}),
		snapshotReload: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "ff_snapshot_reload_seconds",
			Help:    "How long rebuilding environments' snapshots from Postgres took.",
			Buckets: []float64{.001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5},
		}),
		changeRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "ff_change_requests_total",
			Help: "Change requests that reached each status: pending when created, then applied, rejected, cancelled, stale or expired.",
		}, []string{"status"}),
		webhookFailures: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "ff_webhook_failures_total",
			Help: "Emergency webhook deliveries that failed after every try.",
		}),
		notifyReconnects: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "ff_notify_reconnects_total",
			Help: "Times the change listener lost its Postgres LISTEN connection and reconnected.",
		}),
	}
	m.registry.MustRegister(m.sdkRequests, m.sseConnections, m.snapshotReload, m.changeRequests,
		m.webhookFailures, m.notifyReconnects,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return m
}

// Handler serves the metrics in the Prometheus text format.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{Registry: m.registry})
}

// WatchSnapshotVersions exports ff_snapshot_version{env}, read from versions
// at each scrape, so environments no longer served drop out by themselves.
// versions maps "<project>/<environment>" to the version in memory.
func (m *Metrics) WatchSnapshotVersions(versions func() map[string]int64) {
	if m == nil {
		return
	}
	m.registry.MustRegister(&versionCollector{versions: versions})
}

// SDKRequest counts one SDK or OFREP request.
func (m *Metrics) SDKRequest(endpoint string, status int) {
	if m == nil {
		return
	}
	m.sdkRequests.WithLabelValues(endpoint, strconv.Itoa(status)).Inc()
}

// StreamOpened counts an open stream; call the returned func when it closes.
func (m *Metrics) StreamOpened() (closed func()) {
	if m == nil {
		return func() {}
	}
	m.sseConnections.Inc()
	return m.sseConnections.Dec
}

// SnapshotReloaded records how long a reload took.
func (m *Metrics) SnapshotReloaded(d time.Duration) {
	if m == nil {
		return
	}
	m.snapshotReload.Observe(d.Seconds())
}

// ChangeRequests counts n change requests reaching status.
func (m *Metrics) ChangeRequests(status string, n int) {
	if m == nil || n <= 0 {
		return
	}
	m.changeRequests.WithLabelValues(status).Add(float64(n))
}

// WebhookFailed counts a webhook delivery that failed for good.
func (m *Metrics) WebhookFailed() {
	if m == nil {
		return
	}
	m.webhookFailures.Inc()
}

// NotifyReconnected counts a lost LISTEN connection.
func (m *Metrics) NotifyReconnected() {
	if m == nil {
		return
	}
	m.notifyReconnects.Inc()
}

var versionDesc = prometheus.NewDesc("ff_snapshot_version",
	"The version of each environment's snapshot in memory, by \"<project>/<environment>\".", []string{"env"}, nil)

type versionCollector struct {
	versions func() map[string]int64
}

func (c *versionCollector) Describe(ch chan<- *prometheus.Desc) { ch <- versionDesc }

func (c *versionCollector) Collect(ch chan<- prometheus.Metric) {
	for env, v := range c.versions() {
		ch <- prometheus.MustNewConstMetric(versionDesc, prometheus.GaugeValue, float64(v), env)
	}
}
