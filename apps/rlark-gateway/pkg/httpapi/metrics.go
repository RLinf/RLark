package httpapi

import (
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"

	rlarkmetrics "github.com/rlinf/rlark/apps/rlark/pkg/metrics"
)

const (
	subsystem = "gateway"
)

var (
	metrics = newGatewayMetrics()
)

type gatewayMetrics struct {
	requestsTotal   *prometheus.CounterVec
	requestDuration *prometheus.HistogramVec
	inFlight        *prometheus.GaugeVec
}

func newGatewayMetrics() *gatewayMetrics {
	requestsTotal := prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: rlarkmetrics.Namespace,
			Subsystem: subsystem,
			Name:      "requests_total",
			Help:      "Total number of HTTP requests handled by the gateway, partitioned by method, route template, status class, and closed-set error reason (or 'success').",
		},
		// Label values are all drawn from closed sets: HTTP method, gin route
		// template from c.FullPath(), status code as a string, and the
		// MetricReason* constants declared in apierror.go (see design
		// principles §17.3). Resource names, namespaces, tenant IDs and raw
		// error strings are deliberately not used as labels.
		[]string{"method", "path", "status", "reason"},
	)
	requestDuration := prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: rlarkmetrics.Namespace,
			Subsystem: subsystem,
			Name:      "request_duration_seconds",
			Help:      "HTTP request latency in seconds.",
			Buckets:   prometheus.DefBuckets,
		},
		[]string{"method", "path"},
	)
	inFlight := prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: rlarkmetrics.Namespace,
			Subsystem: subsystem,
			Name:      "in_flight_requests",
			Help:      "Current in-flight HTTP requests being handled by the gateway.",
		},
		[]string{"method", "path"},
	)

	rlarkmetrics.Registry.MustRegister(requestsTotal, requestDuration, inFlight)
	return &gatewayMetrics{
		requestsTotal:   requestsTotal,
		requestDuration: requestDuration,
		inFlight:        inFlight,
	}
}

// IncRequest is an exported method. reason must be a closed-set value —
// typically the MetricReasonSuccess sentinel or one of the Code* constants
// declared in apierror.go.
func (m *gatewayMetrics) IncRequest(method, path, status, reason string) {
	m.requestsTotal.WithLabelValues(method, path, status, reason).Inc()
}

// ObserveDuration is an exported method.
func (m *gatewayMetrics) ObserveDuration(method, path string, seconds float64) {
	m.requestDuration.WithLabelValues(method, path).Observe(seconds)
}

// IncInFlight is an exported method.
func (m *gatewayMetrics) IncInFlight(method, path string) {
	m.inFlight.WithLabelValues(method, path).Inc()
}

// DecInFlight is an exported method.
func (m *gatewayMetrics) DecInFlight(method, path string) {
	m.inFlight.WithLabelValues(method, path).Dec()
}

// MetricsMiddleware instruments gin routes with request count, latency, and in-flight gauges.
// The "path" label is the matched route template (e.g. /api/v1/rlinf.io/v1alpha1/jobs/:name).
func MetricsMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		method := c.Request.Method
		path := c.FullPath()
		if path == "" {
			path = "unknown"
		}

		metrics.IncInFlight(method, path)
		c.Next()
		metrics.DecInFlight(method, path)

		status := strconv.Itoa(c.Writer.Status())
		seconds := time.Since(start).Seconds()

		reason := MetricReasonSuccess
		if v, ok := c.Get(gatewayMetricReasonKey); ok {
			if r, isString := v.(string); isString && r != "" {
				reason = r
			}
		}

		metrics.IncRequest(method, path, status, reason)
		metrics.ObserveDuration(method, path, seconds)
	}
}
