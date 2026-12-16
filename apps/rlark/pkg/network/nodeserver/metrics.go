package nodeserver

import (
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	rlarkmetrics "github.com/rlinf/rlark/apps/rlark/pkg/metrics"
)

const subsystem = "nodeserver"

const (
	PathLocalService = "local_service"
	PathUpstream     = "upstream"

	ReasonReadTargetFailed   = "read_target_failed"
	ReasonCredLookupFailed   = "cred_lookup_failed"
	ReasonDialTargetFailed   = "dial_target_failed"
	ReasonDialLocalFailed    = "dial_local_failed"
	ReasonWriteTargetFailed  = "write_target_failed"
	ReasonRelayError         = "relay_error"
	ReasonContextCanceled    = "context_canceled"
	ReasonProxyStatusSuccess = "success"
	ReasonProxyStatusSetup   = "setup_error"
	ReasonProxyStatusRelay   = "relay_error"
)

var (
	metricsOnce sync.Once
	metrics     *nodeServerMetrics
)

func init() {
	metrics = Metrics()
}

// Metrics returns the package-level metrics singleton. Safe to invoke from
// multiple goroutines and from tests that import this package.
func Metrics() *nodeServerMetrics {
	metricsOnce.Do(func() { metrics = newNodeServerMetrics() })
	return metrics
}

type nodeServerMetrics struct {
	connectionsTotal  prometheus.Counter
	connectionsActive prometheus.Gauge
	dialTotal         *prometheus.CounterVec
	sshReconnectTotal *prometheus.CounterVec

	proxyRequestDur  *prometheus.HistogramVec
	proxyErrorsTotal *prometheus.CounterVec
}

// NewNodeServerMetrics constructs collectors and registers them with the
// supplied registerer. Pass prometheus.NewRegistry() for isolated tests.
func NewNodeServerMetrics(reg prometheus.Registerer) *nodeServerMetrics {
	m := &nodeServerMetrics{
		connectionsTotal: prometheus.NewCounter(
			prometheus.CounterOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "connections_total",
				Help:      "Total number of connections accepted on the nodeserver unix socket.",
			},
		),
		connectionsActive: prometheus.NewGauge(
			prometheus.GaugeOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "connections_active",
				Help:      "Current number of active connections on the nodeserver unix socket.",
			},
		),
		dialTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "dial_total",
				Help:      "Total number of upstream dials, by type (direct/ssh) and status (success/error).",
			},
			[]string{"type", "status"},
		),
		sshReconnectTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "ssh_reconnect_total",
				Help:      "Total number of SSH tunnel reconnections, by domain.",
			},
			[]string{"domain"},
		),
		proxyRequestDur: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "proxy_request_duration_seconds",
				Help:      "Wall-clock duration of a nodeserver proxy connection from accept to relay completion.",
				Buckets:   []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5},
			},
			[]string{"path", "status"},
		),
		proxyErrorsTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "proxy_errors_total",
				Help:      "Total number of nodeserver proxy errors, partitioned by upstream path and closed-set reason.",
			},
			[]string{"path", "reason"},
		),
	}
	if reg != nil {
		for _, c := range []prometheus.Collector{
			m.connectionsTotal, m.connectionsActive, m.dialTotal, m.sshReconnectTotal,
			m.proxyRequestDur, m.proxyErrorsTotal,
		} {
			_ = reg.Register(c)
		}
	}
	return m
}

func newNodeServerMetrics() *nodeServerMetrics {
	return NewNodeServerMetrics(rlarkmetrics.Registry)
}

func (m *nodeServerMetrics) IncConnections()          { m.connectionsTotal.Inc() }
func (m *nodeServerMetrics) IncActive()               { m.connectionsActive.Inc() }
func (m *nodeServerMetrics) DecActive()               { m.connectionsActive.Dec() }
func (m *nodeServerMetrics) IncDial(t, s string)      { m.dialTotal.WithLabelValues(t, s).Inc() }
func (m *nodeServerMetrics) IncSSHReconnect(d string) { m.sshReconnectTotal.WithLabelValues(d).Inc() }
func (m *nodeServerMetrics) ObserveProxyRequest(path, status string, d time.Duration) {
	m.proxyRequestDur.WithLabelValues(path, status).Observe(d.Seconds())
}
func (m *nodeServerMetrics) IncProxyError(path, reason string) {
	m.proxyErrorsTotal.WithLabelValues(path, reason).Inc()
}

// OnReconnect returns a callback suitable for sshdialer.Config.OnReconnect.
func OnReconnect() func(domainID string) {
	return func(domainID string) {
		Metrics().IncSSHReconnect(domainID)
	}
}
