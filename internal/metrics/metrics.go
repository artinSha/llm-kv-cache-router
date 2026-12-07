// Package metrics defines the gateway's Prometheus metrics: numbers that a
// monitoring system (Prometheus) collects every few seconds from /metrics,
// for dashboards, alerts and autoscaling.
//
// All metric names start with "gateway_". Times are in seconds, as
// Prometheus convention asks.
package metrics

import (
	"net/http"
	"sort"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics holds the gateway's metrics. Each Metrics has its own registry,
// so tests and several gateways in one process don't clash.
type Metrics struct {
	reg *prometheus.Registry

	Requests *prometheus.CounterVec // finished requests, by route and status code
	Rejected *prometheus.CounterVec // requests refused before reaching a backend, by reason
	// Active counts requests admitted and not yet finished, whether
	// waiting in the queue or running at a backend. This is the
	// autoscaling signal (see deploy/k8s).
	Active prometheus.Gauge

	TTFT       prometheus.Histogram     // time to first token of streamed replies
	InterToken prometheus.Histogram     // time between tokens of streamed replies
	Duration   *prometheus.HistogramVec // whole request, by route

	BackendRequests *prometheus.CounterVec // requests sent, by backend (the routing decisions)
	BackendInFlight *prometheus.GaugeVec   // requests running, by backend
	BackendFailures *prometheus.CounterVec // failures blamed on the backend, by backend

	// Token counts the backends report at the end of streamed replies;
	// cached / prompt is the real cache hit rate.
	PromptTokens prometheus.Counter
	CachedTokens prometheus.Counter
}

// New returns a fresh set of metrics.
func New() *Metrics {
	m := &Metrics{reg: prometheus.NewRegistry()}
	f := factory{m.reg}

	m.Requests = f.counterVec("gateway_requests_total", "Requests finished, by route and HTTP status code.", "route", "code")
	m.Rejected = f.counterVec("gateway_rejected_total",
		"Requests refused before reaching a backend, by reason (unauthorized, rate_limited, queue_full, no_backends).", "reason")
	m.Active = f.gauge("gateway_requests_active", "Requests admitted and not finished: waiting in the queue or running at a backend.")

	// Buckets from 5 ms to ~40 s, doubling: wide enough for TTFT under
	// overload, fine enough for a cache hit.
	latency := prometheus.ExponentialBuckets(0.005, 2, 14)
	m.TTFT = f.histogram("gateway_ttft_seconds", "Time from request arrival to the first streamed event.", latency)
	m.InterToken = f.histogram("gateway_inter_token_seconds", "Time between streamed events.",
		prometheus.ExponentialBuckets(0.001, 2, 12))
	m.Duration = f.histogramVec("gateway_request_duration_seconds", "Time from request arrival to the end of the reply, by route.", latency, "route")

	m.BackendRequests = f.counterVec("gateway_backend_requests_total", "Requests sent to each backend.", "backend")
	m.BackendInFlight = f.gaugeVec("gateway_backend_in_flight", "Requests running at each backend.", "backend")
	m.BackendFailures = f.counterVec("gateway_backend_failures_total",
		"Requests that failed because of the backend (unreachable, 5xx, reply cut off).", "backend")

	m.PromptTokens = f.counter("gateway_prompt_tokens_total", "Prompt tokens, as reported by backends in streamed replies.")
	m.CachedTokens = f.counter("gateway_cached_tokens_total", "Prompt tokens the backends found in their cache.")

	m.reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return m
}

// Handler serves the metrics in Prometheus' text format.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.reg, promhttp.HandlerOpts{})
}

// GaugeFunc adds a gauge whose value is read from fn at each collection,
// for numbers that live elsewhere (like the queue length).
func (m *Metrics) GaugeFunc(name, help string, fn func() float64) {
	m.reg.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: name, Help: help}, fn))
}

// CounterFunc adds a counter read from fn at each collection, with fixed
// labels (may be nil). fn must never decrease.
func (m *Metrics) CounterFunc(name, help string, labels map[string]string, fn func() float64) {
	m.reg.MustRegister(prometheus.NewCounterFunc(prometheus.CounterOpts{Name: name, Help: help, ConstLabels: labels}, fn))
}

// BackendUp adds gateway_backend_up{backend}: 1 if the backend is usable,
// 0 if not, as returned by fn at each collection. Backends come and go,
// so the set of labels is taken from fn each time.
func (m *Metrics) BackendUp(fn func() map[string]bool) {
	m.reg.MustRegister(&upCollector{
		desc: prometheus.NewDesc("gateway_backend_up", "1 if the backend can take requests, else 0.", []string{"backend"}, nil),
		fn:   fn,
	})
}

// ForgetBackend drops a removed backend's per-backend series, so a pool
// that changes over time doesn't leave stale ones behind.
func (m *Metrics) ForgetBackend(id string) {
	m.BackendRequests.DeleteLabelValues(id)
	m.BackendInFlight.DeleteLabelValues(id)
	m.BackendFailures.DeleteLabelValues(id)
}

type upCollector struct {
	desc *prometheus.Desc
	fn   func() map[string]bool
}

func (c *upCollector) Describe(ch chan<- *prometheus.Desc) { ch <- c.desc }

func (c *upCollector) Collect(ch chan<- prometheus.Metric) {
	states := c.fn()
	ids := make([]string, 0, len(states))
	for id := range states {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		v := 0.0
		if states[id] {
			v = 1
		}
		ch <- prometheus.MustNewConstMetric(c.desc, prometheus.GaugeValue, v, id)
	}
}

// factory creates metrics and registers them in one step.
type factory struct{ reg *prometheus.Registry }

func (f factory) counter(name, help string) prometheus.Counter {
	c := prometheus.NewCounter(prometheus.CounterOpts{Name: name, Help: help})
	f.reg.MustRegister(c)
	return c
}

func (f factory) counterVec(name, help string, labels ...string) *prometheus.CounterVec {
	c := prometheus.NewCounterVec(prometheus.CounterOpts{Name: name, Help: help}, labels)
	f.reg.MustRegister(c)
	return c
}

func (f factory) gauge(name, help string) prometheus.Gauge {
	g := prometheus.NewGauge(prometheus.GaugeOpts{Name: name, Help: help})
	f.reg.MustRegister(g)
	return g
}

func (f factory) gaugeVec(name, help string, labels ...string) *prometheus.GaugeVec {
	g := prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: name, Help: help}, labels)
	f.reg.MustRegister(g)
	return g
}

func (f factory) histogram(name, help string, buckets []float64) prometheus.Histogram {
	h := prometheus.NewHistogram(prometheus.HistogramOpts{Name: name, Help: help, Buckets: buckets})
	f.reg.MustRegister(h)
	return h
}

func (f factory) histogramVec(name, help string, buckets []float64, labels ...string) *prometheus.HistogramVec {
	h := prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: name, Help: help, Buckets: buckets}, labels)
	f.reg.MustRegister(h)
	return h
}
