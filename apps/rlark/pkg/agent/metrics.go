package agent

import (
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	rlarkmetrics "github.com/rlinf/rlark/apps/rlark/pkg/metrics"
)

const subsystem = "agent"

const (
	ReasonWebsocketDial   = "websocket_dial"
	ReasonContextCanceled = "context_canceled"
	ReasonServerError     = "server_error"
	ReasonSessionClosed   = "session_closed"

	// imagepull Provider 闭集常量（subsystem=agent）。
	providerImagePull    = "imagepull"
	opImageExists        = "image_exists"
	opImagePull          = "image_pull"
	resultSuccessImgPull = "success"
	resultErrorImgPull   = "error"
)

var (
	metricsOnce sync.Once
	m           *agentMetrics
)

func init() {
	m = Metrics()
}

// Metrics returns the package-level metrics singleton, lazily initialised on
// first call. Safe to invoke from multiple goroutines.
func Metrics() *agentMetrics {
	metricsOnce.Do(func() { m = newAgentMetrics() })
	return m
}

type agentMetrics struct {
	tunnelConnectTotal   *prometheus.CounterVec
	tunnelConnectDur     *prometheus.HistogramVec
	tunnelActive         *prometheus.GaugeVec
	tunnelReconnectTotal *prometheus.CounterVec

	// Provider metrics（imagepull）。provider 标签固定为 "imagepull"；
	// operation 是 image_exists 或 image_pull；result / reason 都是闭集。
	providerCallTotal    *prometheus.CounterVec
	providerCallDuration *prometheus.HistogramVec
	providerHealth       *prometheus.GaugeVec
}

// NewAgentMetrics constructs collectors and registers them with the supplied
// registerer. Production code calls Metrics() for the default registry;
// tests pass a throwaway prometheus.NewRegistry().
func NewAgentMetrics(reg prometheus.Registerer) *agentMetrics {
	m := &agentMetrics{
		tunnelConnectTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "tunnel_connect_total",
				Help:      "Total number of agent registration tunnel WebSocket connection attempts, partitioned by role and outcome.",
			},
			[]string{"role", "status"},
		),
		tunnelConnectDur: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "tunnel_connect_duration_seconds",
				Help:      "Wall-clock duration of an agent registration tunnel WebSocket connection attempt.",
				Buckets:   []float64{0.1, 0.25, 0.5, 1, 2.5, 5, 10, 20},
			},
			[]string{"role", "status"},
		),
		tunnelActive: prometheus.NewGaugeVec(
			prometheus.GaugeOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "tunnel_active",
				Help:      "Current number of active agent registration tunnel WebSocket sessions.",
			},
			[]string{"role"},
		),
		tunnelReconnectTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "tunnel_reconnect_total",
				Help:      "Total number of agent registration tunnel reconnect attempts, partitioned by role and failure reason.",
			},
			[]string{"role", "reason"},
		),
		providerCallTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "provider_call_total",
				Help:      "Total number of calls to Agent-side Provider boundaries (image puller runtime), partitioned by provider/operation/result/reason.",
			},
			[]string{"provider", "operation", "result", "reason"},
		),
		providerCallDuration: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "provider_call_duration_seconds",
				Help:      "Wall-clock duration of one image puller runtime call, partitioned by provider/operation/result.",
				Buckets:   []float64{0.5, 1, 2.5, 5, 10, 30, 60, 120, 300, 600, 1200},
			},
			[]string{"provider", "operation", "result"},
		),
		providerHealth: prometheus.NewGaugeVec(
			prometheus.GaugeOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "provider_health",
				Help:      "Health snapshot for Agent-side Provider boundaries — 1=image runtime reachable, 0=unhealthy.",
			},
			[]string{"provider"},
		),
	}
	if reg != nil {
		for _, c := range []prometheus.Collector{
			m.tunnelConnectTotal, m.tunnelConnectDur, m.tunnelActive, m.tunnelReconnectTotal,
			m.providerCallTotal, m.providerCallDuration, m.providerHealth,
		} {
			_ = reg.Register(c)
		}
	}
	return m
}

func newAgentMetrics() *agentMetrics {
	return NewAgentMetrics(rlarkmetrics.Registry)
}

func (m *agentMetrics) incTunnelConnect(role, status string, elapsedSeconds float64) {
	m.tunnelConnectTotal.WithLabelValues(role, status).Inc()
	m.tunnelConnectDur.WithLabelValues(role, status).Observe(elapsedSeconds)
}

func (m *agentMetrics) incTunnelActive(role string) {
	m.tunnelActive.WithLabelValues(role).Inc()
}

func (m *agentMetrics) decTunnelActive(role string) {
	m.tunnelActive.WithLabelValues(role).Dec()
}

func (m *agentMetrics) incTunnelReconnect(role, reason string) {
	m.tunnelReconnectTotal.WithLabelValues(role, reason).Inc()
}

// ObserveProviderCall records one Agent-side Provider boundary call (image
// puller runtime). All four label values must draw from the local closed-set
// constants declared above. This function is thin — it only normalises the
// reason on success and otherwise defers to the collector vectors.
func (m *agentMetrics) ObserveProviderCall(provider, operation, result, reason string, elapsed time.Duration) {
	if result == resultSuccessImgPull {
		reason = "success"
	}
	m.providerCallTotal.WithLabelValues(provider, operation, result, reason).Inc()
	m.providerCallDuration.WithLabelValues(provider, operation, result).Observe(elapsed.Seconds())
}

// SetProviderHealth updates the imagepull provider health gauge. 1=image
// runtime reachable, 0=unhealthy. Puller.Run should call this after each
// periodic ImageExists probe.
func (m *agentMetrics) SetProviderHealth(provider string, isHealthy bool) {
	val := 0.0
	if isHealthy {
		val = 1.0
	}
	m.providerHealth.WithLabelValues(provider).Set(val)
}
