package sshdialer

import (
	"sync"

	"github.com/prometheus/client_golang/prometheus"

	rlarkmetrics "github.com/rlinf/rlark/apps/rlark/pkg/metrics"
)

const subsystem = "sshdialer"

// Reason enum used by the reconnect and channel dial counters. Declared as
// package-level constants so every call site shares a single closed set of
// values — new reasons require adding a constant here and are never derived
// from runtime error strings.
const (
	ReasonKeepaliveFailed     = "keepalive_failed"
	ReasonKeepaliveTimeout    = "keepalive_timeout"
	ReasonChannelDialError    = "channel_dial_error"
	ReasonChannelIOError      = "channel_io_error"
	ReasonClientConfigChanged = "client_config_changed"
	ReasonCleanupEviction     = "cleanup_eviction"
	ReasonChannelOverflow     = "channel_overflow"
	ReasonContextCanceled     = "context_canceled"
	ReasonOverloaded          = "overloaded"
	ReasonTimeout             = "timeout"
	ReasonNetwork             = "network"
	ReasonDomainRemoved       = "domain_removed"
	ReasonAuth                = "auth"
)

var (
	metricsOnce sync.Once
	m           *sshDialerMetrics
)

func init() {
	m = Metrics()
}

// Metrics returns the package-level metrics singleton, lazily initialised on
// first call. Safe to invoke from multiple goroutines; subsequent calls from
// other packages (notably nodeserver) do not re-register the collectors.
func Metrics() *sshDialerMetrics {
	metricsOnce.Do(func() { m = newSSHDialerMetrics() })
	return m
}

type sshDialerMetrics struct {
	transportEstablishTotal *prometheus.CounterVec
	transportEstablishDur   *prometheus.HistogramVec
	transportBytesTotal     *prometheus.CounterVec
	poolOpenTransports      *prometheus.GaugeVec
	poolActiveChannels      *prometheus.GaugeVec
	channelDialTotal        *prometheus.CounterVec
	transportReconnectTotal *prometheus.CounterVec
}

// NewSSHDialerMetrics constructs the collectors and registers them with the
// supplied registerer. Used by tests with a throwaway registry; production
// code calls Metrics() instead, which registers against the default registry
// once.
func NewSSHDialerMetrics(reg prometheus.Registerer) *sshDialerMetrics {
	m := &sshDialerMetrics{
		transportEstablishTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "transport_establish_total",
				Help:      "Total number of SSH transport establishment attempts, partitioned by domain and outcome.",
			},
			[]string{"domain", "status"},
		),
		transportEstablishDur: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "transport_establish_duration_seconds",
				Help:      "Wall-clock duration of an SSH transport establishment (dial + handshake).",
				Buckets:   []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 20},
			},
			[]string{"domain", "status"},
		),
		transportBytesTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "transport_bytes_total",
				Help:      "Total number of bytes forwarded through SSH transport channels.",
			},
			[]string{"domain", "direction"},
		),
		poolOpenTransports: prometheus.NewGaugeVec(
			prometheus.GaugeOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "pool_open_transports",
				Help:      "Current number of open SSH transports per domain.",
			},
			[]string{"domain"},
		),
		poolActiveChannels: prometheus.NewGaugeVec(
			prometheus.GaugeOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "pool_active_channels",
				Help:      "Current number of active multiplexed SSH channels per domain.",
			},
			[]string{"domain"},
		),
		channelDialTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "channel_dial_total",
				Help:      "Total number of SSH channel dial attempts, partitioned by domain, outcome, and classified failure reason.",
			},
			[]string{"domain", "status", "reason"},
		),
		transportReconnectTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Namespace: rlarkmetrics.Namespace,
				Subsystem: subsystem,
				Name:      "transport_reconnect_total",
				Help:      "Total number of SSH transport reconnect attempts, partitioned by domain and trigger reason.",
			},
			[]string{"domain", "reason"},
		),
	}
	if reg != nil {
		for _, c := range []prometheus.Collector{
			m.transportEstablishTotal, m.transportEstablishDur,
			m.transportBytesTotal, m.poolOpenTransports, m.poolActiveChannels,
			m.channelDialTotal, m.transportReconnectTotal,
		} {
			_ = reg.Register(c) // ignore AlreadyRegistered; tests pass fresh registries
		}
	}
	return m
}

// newSSHDialerMetrics is the production constructor; it uses the shared RLark
// registry and is called exactly once via Metrics().
func newSSHDialerMetrics() *sshDialerMetrics {
	return NewSSHDialerMetrics(rlarkmetrics.Registry)
}

// Observe methods below are documented next to the call sites in
// dialer.go / pool.go / maintenance.go / agent/tunnel.go.

func (m *sshDialerMetrics) incTransportEstablish(domain, status string, elapsedSeconds float64) {
	m.transportEstablishTotal.WithLabelValues(domain, status).Inc()
	m.transportEstablishDur.WithLabelValues(domain, status).Observe(elapsedSeconds)
}

func (m *sshDialerMetrics) incTransportBytes(domain, direction string, n int) {
	if n > 0 {
		m.transportBytesTotal.WithLabelValues(domain, direction).Add(float64(n))
	}
}

func (m *sshDialerMetrics) incTransportOpen(domain string) {
	m.poolOpenTransports.WithLabelValues(domain).Inc()
}

func (m *sshDialerMetrics) decTransportOpen(domain string) {
	m.poolOpenTransports.WithLabelValues(domain).Dec()
}

func (m *sshDialerMetrics) incChannel(domain string) {
	m.poolActiveChannels.WithLabelValues(domain).Inc()
}

func (m *sshDialerMetrics) decChannel(domain string) {
	m.poolActiveChannels.WithLabelValues(domain).Dec()
}

func (m *sshDialerMetrics) incChannelDial(domain, status, reason string) {
	m.channelDialTotal.WithLabelValues(domain, status, reason).Inc()
}

func (m *sshDialerMetrics) incTransportReconnect(domain, reason string) {
	m.transportReconnectTotal.WithLabelValues(domain, reason).Inc()
}
