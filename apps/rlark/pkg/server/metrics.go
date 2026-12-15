package server

import (
	"fmt"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	rlarkmetrics "github.com/rlinf/rlark/apps/rlark/pkg/metrics"
)

const (
	subsystem = "server"

	ReasonNoSession       = "no_session"
	ReasonUpstreamTimeout = "upstream_timeout"
	ReasonConnectionReset = "connection_reset"
	ReasonDial            = "dial"
	ReasonTLS             = "tls"
	ReasonHTTPError       = "http_error"
	ReasonUnknown         = "unknown"

	// Provider 闭集常量，SSH relay 专属。
	providerSSHRelay = "ssh_relay"
	opDial           = "dial"
	opTunnelConnect  = "tunnel_connect"
	resultSuccess    = "success"
	resultError      = "error"
	// SSH relay reason 闭集。
	reasonRelaySuccess        = "success"
	reasonRelayConnRefused    = "connect_refused"
	reasonRelayHandshake      = "handshake_failed"
	reasonRelayDialCanceled   = "context_canceled"
	reasonRelayNoSession      = "no_active_session"
	reasonRelayAuthDenied     = "auth_denied"
	reasonRelayBackendUnavail = "backend_unavailable"
)

var (
	metricsOnce sync.Once
	metrics     *serverMetrics
)

func init() {
	metrics = Metrics()
}

// Metrics returns the package-level metrics singleton. Safe to invoke from
// multiple goroutines and from tests that do not otherwise import this file.
func Metrics() *serverMetrics {
	metricsOnce.Do(func() { metrics = newServerMetrics() })
	return metrics
}

type serverMetrics struct {
	proxyRequestsTotal *prometheus.CounterVec
	peerConnections    prometheus.Gauge
	sshConnections     *prometheus.CounterVec

	proxyRequestDur  *prometheus.HistogramVec
	proxyErrorsTotal *prometheus.CounterVec

	// Provider metrics (ssh_relay). provider 标签固定为 "ssh_relay"；
	// operation 是 Dial 或 tunnel_connect；result / reason 都是闭集。
	providerCallTotal    *prometheus.CounterVec
	providerCallDuration *prometheus.HistogramVec
	providerHealth       *prometheus.GaugeVec
}

// NewServerMetrics constructs the collectors and registers them with the
// supplied registerer. Pass prometheus.NewRegistry() for isolated tests.
func NewServerMetrics(reg prometheus.Registerer) *serverMetrics {
	m := &serverMetrics{
		proxyRequestsTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "proxy_requests_total",
				Help:      "Total number of HTTP requests proxied by the server.",
			},
			[]string{"target", "status"},
		),
		peerConnections: prometheus.NewGauge(
			prometheus.GaugeOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "peer_connections",
				Help:      "Current number of peer server connections.",
			},
		),
		sshConnections: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "ssh_connections_total",
				Help:      "Total number of SSH connections handled by the server.",
			},
			[]string{"user", "status"},
		),
		proxyRequestDur: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "proxy_request_duration_seconds",
				Help:      "Wall-clock duration of a proxied HTTP request.",
				Buckets:   []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
			},
			[]string{"target", "status"},
		),
		proxyErrorsTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "proxy_errors_total",
				Help:      "Total number of reverse-proxy errors, partitioned by target and classified failure reason.",
			},
			[]string{"target", "reason"},
		),
		providerCallTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "provider_call_total",
				Help:      "Total number of calls to Server-side Provider boundaries (SSH relay dial and tunnel connect), partitioned by provider/operation/result/reason.",
			},
			[]string{"provider", "operation", "result", "reason"},
		),
		providerCallDuration: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "provider_call_duration_seconds",
				Help:      "Wall-clock duration of one SSH relay Provider call, partitioned by provider/operation/result.",
				Buckets:   []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5},
			},
			[]string{"provider", "operation", "result"},
		),
		providerHealth: prometheus.NewGaugeVec(
			prometheus.GaugeOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "provider_health",
				Help:      "Health snapshot for Server-side Provider boundaries — 1=healthy, 0=unhealthy.",
			},
			[]string{"provider"},
		),
	}
	if reg != nil {
		for _, c := range []prometheus.Collector{
			m.proxyRequestsTotal, m.peerConnections, m.sshConnections,
			m.proxyRequestDur, m.proxyErrorsTotal,
			m.providerCallTotal, m.providerCallDuration, m.providerHealth,
		} {
			_ = reg.Register(c)
		}
	}
	return m
}

func newServerMetrics() *serverMetrics {
	return NewServerMetrics(rlarkmetrics.Registry)
}

func (m *serverMetrics) IncProxyRequest(target, status string) {
	m.proxyRequestsTotal.WithLabelValues(target, status).Inc()
}

func (m *serverMetrics) SetPeerConnections(cnt int) {
	m.peerConnections.Set(float64(cnt))
}

func (m *serverMetrics) IncSSHConnection(user, status string) {
	m.sshConnections.WithLabelValues(user, status).Inc()
}

func (m *serverMetrics) ObserveProxyRequest(target, status string, duration time.Duration) {
	m.proxyRequestDur.WithLabelValues(target, status).Observe(duration.Seconds())
}

func (m *serverMetrics) IncProxyError(target, reason string) {
	m.proxyErrorsTotal.WithLabelValues(target, reason).Inc()
}

// ObserveProviderCall records one Server-side Provider boundary call. All
// four label values must draw from the local closed-set constants
// (providerSSHRelay / opDial / opTunnelConnect / resultSuccess / resultError,
// and reasonRelay*). This function is thin — it only validates the provider
// field and otherwise defers to CounterVec / HistogramVec.
func (m *serverMetrics) ObserveProviderCall(provider, operation, result, reason string, elapsed time.Duration) {
	// Unknown providers are still recorded so drift is visible; this is a
	// guardrail against callers inventing their own provider value.
	if result == resultSuccess {
		reason = reasonRelaySuccess
	}
	m.providerCallTotal.WithLabelValues(provider, operation, result, reason).Inc()
	m.providerCallDuration.WithLabelValues(provider, operation, result).Observe(elapsed.Seconds())
}

// SetProviderHealth updates the ssh_relay health gauge. 1=at least one
// active Session exists (tunnel healthy), 0=none. Called from the Server
// session manager whenever the active session count changes.
func (m *serverMetrics) SetProviderHealth(provider string, isHealthy bool) {
	val := 0.0
	if isHealthy {
		val = 1.0
	}
	m.providerHealth.WithLabelValues(provider).Set(val)
}

// ClassifyRelayError maps a general error to one of the SSH relay reason
// constants. Unknown errors fall back to reasonRelayBackendUnavail so the
// label never grows with arbitrary error text. Exported so callers can use
// the same classification when deciding what to pass as the reason label.
func ClassifyRelayError(err error) string {
	if err == nil {
		return reasonRelaySuccess
	}
	msg := err.Error()
	switch {
	case containsOne(msg, "connection refused", "no such host", "i/o timeout", "ECONNREFUSED"):
		return reasonRelayConnRefused
	case containsOne(msg, "handshake", "auth", "permission denied", "certificate"):
		return reasonRelayHandshake
	case containsOne(msg, "context canceled", "context deadline exceeded"):
		return reasonRelayDialCanceled
	case containsOne(msg, "no active session", "session not found", "no_session"):
		return reasonRelayNoSession
	case containsOne(msg, "unauthorized", "forbidden", "auth denied"):
		return reasonRelayAuthDenied
	default:
		return reasonRelayBackendUnavail
	}
}

// containsOne reports whether haystack contains any of the supplied needles.
// A tiny helper that lets ClassifyRelayError keep a flat switch without
// duplication.
func containsOne(haystack string, needles ...string) bool {
	for _, n := range needles {
		if len(n) > 0 && len(haystack) >= len(n) && (indexOf(haystack, n) >= 0) {
			return true
		}
	}
	return false
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// fmt 目前没用到，保留 import 方便后续加 verbose 错误日志时用。
var _ = fmt.Sprintf
