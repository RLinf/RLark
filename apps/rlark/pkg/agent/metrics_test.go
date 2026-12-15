package agent

import (
	"fmt"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	dto "github.com/prometheus/client_model/go"
)

func histogramSampleCount(t *testing.T, reg *prometheus.Registry, name string, labels map[string]string) (uint64, error) {
	t.Helper()
	fams, err := reg.Gather()
	if err != nil {
		return 0, err
	}
	for _, fam := range fams {
		if fam.GetName() != name {
			continue
		}
		for _, m := range fam.GetMetric() {
			if !labelsMatch(m.GetLabel(), labels) {
				continue
			}
			return m.GetHistogram().GetSampleCount(), nil
		}
	}
	return 0, fmt.Errorf("metric family %q not found in registry", name)
}

func labelsMatch(got []*dto.LabelPair, want map[string]string) bool {
	if len(got) != len(want) {
		return false
	}
	for _, lp := range got {
		if v, ok := want[lp.GetName()]; !ok || v != lp.GetValue() {
			return false
		}
	}
	return true
}

func newTestMetrics(t *testing.T) (*agentMetrics, *prometheus.Registry) {
	t.Helper()
	reg := prometheus.NewRegistry()
	return NewAgentMetrics(reg), reg
}

func TestNewAgentMetricsRegistersAllCollectors(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := NewAgentMetrics(reg)

	// All four collectors are Vec types and only emit families after samples.
	m.tunnelConnectTotal.WithLabelValues("cluster", "ok").Inc()
	m.tunnelConnectDur.WithLabelValues("cluster", "ok").Observe(0.01)
	m.tunnelActive.WithLabelValues("cluster").Inc()
	m.tunnelReconnectTotal.WithLabelValues("cluster", ReasonServerError).Inc()

	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	if len(families) != 4 {
		t.Fatalf("expected 4 families, got %d", len(families))
	}

	want := map[string]bool{
		"rlark_agent_tunnel_connect_total":            true,
		"rlark_agent_tunnel_connect_duration_seconds": true,
		"rlark_agent_tunnel_active":                   true,
		"rlark_agent_tunnel_reconnect_total":          true,
	}
	for _, fam := range families {
		if !want[fam.GetName()] {
			t.Errorf("unexpected family: %s", fam.GetName())
		}
		delete(want, fam.GetName())
	}
	for name := range want {
		t.Errorf("missing expected family: %s", name)
	}
}

func TestNewAgentMetricsNilRegisterer(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("NewAgentMetrics(nil) panicked: %v", r)
		}
	}()
	_ = NewAgentMetrics(nil)
}

func TestNewAgentMetricsIgnoresDuplicateRegistration(t *testing.T) {
	reg := prometheus.NewRegistry()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("duplicate registration panicked: %v", r)
		}
	}()
	_ = NewAgentMetrics(reg)
	_ = NewAgentMetrics(reg)
}

func TestIncTunnelConnectRecordsBothCounters(t *testing.T) {
	m, _ := newTestMetrics(t)

	m.incTunnelConnect("cluster", "success", 0.8)
	m.incTunnelConnect("cluster", "success", 0.3)
	m.incTunnelConnect("node", "error", 2.5)

	if got := testutil.ToFloat64(m.tunnelConnectTotal.WithLabelValues("cluster", "success")); got != 2 {
		t.Errorf("connect[cluster,success] = %v, want 2", got)
	}
	if got := testutil.ToFloat64(m.tunnelConnectTotal.WithLabelValues("node", "error")); got != 1 {
		t.Errorf("connect[node,error] = %v, want 1", got)
	}
}

func TestTunnelActiveGauge(t *testing.T) {
	m, _ := newTestMetrics(t)

	m.incTunnelActive("cluster")
	m.incTunnelActive("cluster")
	m.decTunnelActive("cluster")

	if got := testutil.ToFloat64(m.tunnelActive.WithLabelValues("cluster")); got != 1 {
		t.Errorf("tunnel active cluster = %v, want 1", got)
	}

	// role 标签在不同 role 间独立
	m.incTunnelActive("node")
	if got := testutil.ToFloat64(m.tunnelActive.WithLabelValues("node")); got != 1 {
		t.Errorf("tunnel active node = %v, want 1", got)
	}
}

func TestTunnelReconnectClosedSetReasons(t *testing.T) {
	m, reg := newTestMetrics(t)

	for _, reason := range []string{
		ReasonWebsocketDial, ReasonContextCanceled, ReasonServerError, ReasonSessionClosed,
	} {
		m.incTunnelReconnect("cluster", reason)
	}

	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	if len(families) != 1 {
		t.Fatalf("expected 1 family, got %d", len(families))
	}

	got := testutil.ToFloat64(m.tunnelReconnectTotal.WithLabelValues("cluster", ReasonWebsocketDial))
	if got != 1 {
		t.Errorf("reconnect websocket_dial = %v, want 1", got)
	}
}

func TestTunnelReconnectConcurrent(t *testing.T) {
	m, _ := newTestMetrics(t)

	done := make(chan struct{})
	for i := 0; i < 32; i++ {
		go func() {
			defer func() { done <- struct{}{} }()
			m.incTunnelReconnect("cluster", ReasonServerError)
		}()
	}
	for i := 0; i < 32; i++ {
		<-done
	}

	if got := testutil.ToFloat64(m.tunnelReconnectTotal.WithLabelValues("cluster", ReasonServerError)); got != 32 {
		t.Errorf("concurrent reconnect = %v, want 32", got)
	}
}

func TestMetricsSingletonLazilyInitialised(t *testing.T) {
	first := Metrics()
	second := Metrics()
	if first != second {
		t.Fatalf("Metrics() returned two different pointers: %p vs %p", first, second)
	}
}

// TestTunnelConnectDurationObserve 确认 Observe 接受 float64，
// 且多次 Observe 能被 histogram 正确累计到同一个 series。
func TestTunnelConnectDurationObserve(t *testing.T) {
	m, reg := newTestMetrics(t)

	m.incTunnelConnect("cluster", "success", 0.1)
	m.incTunnelConnect("cluster", "success", 5*time.Second.Seconds())

	count, err := histogramSampleCount(t, reg, "rlark_agent_tunnel_connect_duration_seconds",
		map[string]string{"role": "cluster", "status": "success"})
	if err != nil {
		t.Fatalf("histogramSampleCount: %v", err)
	}
	if count != 2 {
		t.Errorf("duration histogram sample count = %d, want 2", count)
	}
}
